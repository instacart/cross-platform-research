package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fskey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// Hooks that let tests make file operations fail where permissions cannot.
var (
	mkWorktreeErrHook   = testhooks.NewErrHook()
	mkActionDirErrHook  = testhooks.NewErrHook()
	infoErrHook         = testhooks.NewErrHook()
	markerErrHook       = testhooks.NewErrHook()
	markerCreateErrHook = testhooks.NewErrHook()
	closeDirErrHook     = testhooks.NewErrHook()
	mkUserDirErrHook    = testhooks.NewErrHook()
	mkRunsDirErrHook    = testhooks.NewErrHook()
	statUserDirErrHook  = testhooks.NewErrHook()
	mkRunDirErrHook     = testhooks.NewErrHook()
	renameErrHook       = testhooks.NewErrHook()
	stagingMkdirErrHook = testhooks.NewErrHook()
	ignoreWriteErrHook  = testhooks.NewErrHook()
	copyInfoErrHook     = testhooks.NewErrHook()
	copyMkdirErrHook    = testhooks.NewErrHook()
	copyOpenErrHook     = testhooks.NewErrHook()
	copyCopyErrHook     = testhooks.NewErrHook()
)

// outDir is the directory of the project where the outputs of the targets
// are copied to, one directory per target.
const outDir = "tj-out"

// runsDirName is the directory, inside the one of the user, that holds the runs
// and nothing else: <temp>/tj-<uid>/runs/<id>/ and <temp>/tj-<uid>/runs/<id>.json.
// Whatever is in it is tj's, so every .json file there is the marker of a run.
const runsDirName = "runs"

// markerSuffix is the end of the name of the marker of a run: the run in
// runs/<id>/ has its marker in runs/<id>.json, next to the directory and not
// inside it, so that it can outlive the directory (see runDir).
const markerSuffix = ".json"

// uidHook lets a test pretend to be another user.
var uidHook = testhooks.NewValueHook[int]()

// runDir is the temporary directory of one run, <temp>/tj-<uid>/runs/<random>: the
// directory of the user has a runs directory that holds all the runs, so the runs
// can be listed without looking through the temporary directory, and a
// private directory (mode 0700) keeps other users out. Inside the run there
// is one directory for each action (<n>/worktree and <n>/worktree.json,
// numbered 1, 2, 3 in the order the actions are made, whatever the name of the
// target). The run has a marker next to it, <random>.json (its format, the
// process, whether the run is kept, when it started): it is created before
// the directory and removed after it, so the directory never exists without
// its marker, and a run whose directory was not fully removed can still be
// found by its marker.
type runDir struct {
	path string
	// marker is the path of the marker file of the run, path + markerSuffix.
	marker string
	keep   bool
	// actions counts the actions made so far; the next one is numbered after it.
	actions int
	// cache is where the outputs of the targets are kept; nil when there is none.
	cache *cache
	// ran and restored count the targets that ran their command and those
	// that were answered by the cache.
	ran, restored atomic.Int32
}

// ensureUserDir makes (when it is not there) and checks <temp>/tj-<uid>, the
// directory of the current user (the runs are in its runs directory): it must
// be a real directory, not a link, owned by the user and private to them,
// because the temporary directory is shared and someone else may have made it
// first.
func ensureUserDir(tempDir string) (string, error) {
	uid := uidHook.Apply(os.Getuid())
	path := filepath.Join(tempDir, "tj-"+strconv.Itoa(uid))
	if err := mkUserDirErrHook.Apply(os.Mkdir(path, 0o700)); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", merrors.Wrap(err)
	}
	info, err := os.Lstat(path)
	if err = statUserDirErrHook.Apply(err); err != nil {
		return "", merrors.Wrap(err)
	}
	// Systems that say who owns a file (Unix) are the ones where the owner and the
	// mode of a directory mean what these checks need; elsewhere (Windows reports
	// 0777 for a directory) both are skipped.
	owner, ok := fileOwner(info)
	switch {
	case !info.IsDir():
		return "", merrors.Errorf("%s is not a directory (is it a link?): it must be the private directory of tj for the current user", path)
	case ok && owner != uid:
		return "", merrors.Errorf("%s belongs to another user (uid %d)", path, owner)
	case ok && info.Mode().Perm() != 0o700:
		return "", merrors.Errorf("%s is %v: it must be private to the current user (0700)", path, info.Mode().Perm())
	}
	return path, nil
}

// newRunDir makes the directory of a run under tempDir. With keep the
// worktrees are not removed when the actions end, nor the directory when the
// run ends.
func newRunDir(tempDir string, keep bool) (*runDir, error) {
	if tempDir == "" {
		return nil, merrors.New("Options.TempDir is empty")
	}
	userDir, err := ensureUserDir(tempDir)
	if err != nil {
		return nil, err
	}
	runs := filepath.Join(userDir, runsDirName)
	if err := mkRunsDirErrHook.Apply(os.Mkdir(runs, 0o700)); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, merrors.Wrap(err)
	}

	// The marker first: its name (<random>.json) is made unique by creating it, and the
	// directory takes the same name without the suffix. Until the run is made, what is
	// made is undone on every way out: the file is closed and removed.
	f, err := os.CreateTemp(runs, "*"+markerSuffix)
	success := false
	defer func() {
		if f != nil && !success { // (f is only set after an error when a test made the error up)
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if err = markerCreateErrHook.Apply(err); err != nil {
		return nil, merrors.Wrap(err)
	}
	marker := f.Name()
	data, _ := json.Marshal(runMarker{Format: markerFormat, PID: os.Getpid(), Keep: keep, Host: thisHost(), Started: nowHook.Apply(time.Now()).UTC()}) // cannot fail: plain fields
	_, writeErr := f.Write(append(data, '\n'))
	closeErr := f.Close()
	if err := markerErrHook.Apply(errors.Join(writeErr, closeErr)); err != nil {
		return nil, merrors.Wrap(err)
	}

	path := strings.TrimSuffix(marker, markerSuffix)
	if err := mkRunDirErrHook.Apply(os.Mkdir(path, 0o700)); err != nil {
		return nil, merrors.Wrap(err)
	}
	success = true
	return &runDir{path: path, marker: marker, keep: keep}, nil
}

// worktreeInfo is the content of worktree.json, next to the worktree of an
// action: what a person looking at a kept run needs to know about it.
type worktreeInfo struct {
	// Target is the name of the target the action belongs to.
	Target string `json:"target"`
}

// newWorktree makes the directory of an action (private, like the run
// directory), named by the number of the action in the run (1, 2, 3, ...),
// with the worktree in it and a worktree.json that says which target the
// action is for. The number does not depend on the name of the target, and a
// target can have several actions. It returns the worktree and the function
// that removes the action's directory, which does nothing when the run keeps
// its worktrees.
func (r *runDir) newWorktree(target string) (worktree string, remove func() error, err error) {
	r.actions++
	root := filepath.Join(r.path, strconv.Itoa(r.actions))
	if err := mkActionDirErrHook.Apply(os.Mkdir(root, 0o700)); err != nil {
		return "", nil, merrors.Wrap(err)
	}
	remove = func() error { return removeTree(root) }
	if r.keep {
		remove = func() error { return nil }
	}
	info, _ := json.Marshal(worktreeInfo{Target: target}) // cannot fail: a struct of strings
	if err := infoErrHook.Apply(os.WriteFile(filepath.Join(root, "worktree.json"), append(info, '\n'), 0o600)); err != nil {
		_ = removeTree(root)
		return "", nil, merrors.Wrap(err)
	}
	worktree = filepath.Join(root, "worktree")
	if err := mkWorktreeErrHook.Apply(os.Mkdir(worktree, 0o755)); err != nil {
		_ = removeTree(root)
		return "", nil, merrors.Wrap(err)
	}
	return worktree, remove, nil
}

// close removes the run directory and then its marker, unless the run keeps its
// worktrees. The marker goes last: if the directory cannot be removed, the
// marker stays and a later cleanup finds the run.
func (r *runDir) close() error {
	if r.keep {
		return nil
	}
	if err := closeDirErrHook.Apply(removeTree(r.path)); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot remove the run directory %s", r.path))
	}
	_, err := removeMarker(r.marker)
	return err
}

// removeTree removes a directory tree. A command can leave directories
// that are not writable (the module cache of Go does), which RemoveAll cannot
// delete, so on failure the directories are made writable and it tries once more.
func removeTree(root string) error {
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil // keep going whatever happens
	})
	return merrors.Wrap(os.RemoveAll(root))
}

// copyInputs copies the inputs of a target from the project into the worktree,
// at the same relative paths.
func copyInputs(projectDir, worktree string, inputs []string) error {
	project := os.DirFS(projectDir)
	for _, in := range inputs {
		if name, ok := strings.CutPrefix(in, ":"); ok {
			if err := copyOutputsOf(projectDir, worktree, name); err != nil {
				return merrors.Wrap(err, merrors.WithMessagef("input %s", in))
			}
			continue
		}
		if err := checkSource(projectDir, in); errors.Is(err, fs.ErrNotExist) {
			return merrors.Errorf("input %s does not exist in the project", in)
		} else if err != nil {
			return merrors.Wrap(err, merrors.WithMessagef("input %s", in))
		}
		if err := copyTree(project, in, worktree); err != nil {
			return err
		}
	}
	return nil
}

// copyOutputsOf copies the outputs of the target name, which ran earlier and
// left them in tj-out/<name>, into the worktree at their own relative paths.
func copyOutputsOf(projectDir, worktree, name string) error {
	dir := filepath.Join(projectDir, outDir, name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return merrors.Errorf("the outputs of target %s are not in %s: it did not run before", name, filepath.Join(outDir, name))
	}
	return copyTree(os.DirFS(dir), ".", worktree)
}

// extractOutputs copies the outputs of a target from the worktree to
// <projectDir>/tj-out/<target>/ and returns what they are: the manifest of the
// files, which has the key of the fileset they make (its Key is checked here, so a
// name that a manifest cannot hold fails the target).
// The outputs are put together in a new staging directory under tj-out and then
// moved into place, so a failure leaves what an earlier run produced and a
// success replaces it completely. The key is made from that staged copy, so it
// does not depend on what is in tj-out/<target> (another run that replaces it, or
// a person who edits it, does not change it); another process of the same user
// could still write into the staging directory before it is moved. A target
// without outputs has the key of the empty fileset.
func extractOutputs(ctx context.Context, stderr io.Writer, worktree, projectDir, target string, outputs []string, keep func(dir string, m manifest.Manifest) error) (manifest.Manifest, error) {
	dst := filepath.Join(projectDir, outDir, target)
	if len(outputs) == 0 {
		// Kept before the old outputs are removed, like for any other target: a failing keep leaves them.
		if err := keepOutputsOf(keep, "", manifest.Manifest{}); err != nil {
			return manifest.Manifest{}, err
		}
		if err := os.RemoveAll(dst); err != nil {
			return manifest.Manifest{}, merrors.Wrap(err)
		}
		return manifest.Manifest{}, nil
	}
	var m manifest.Manifest
	err := withStaging(ctx, stderr, projectDir, target, func(staging string) error {
		tree := os.DirFS(worktree)
		for _, out := range outputs {
			if err := ctx.Err(); err != nil {
				return merrors.Wrap(err)
			}
			if err := checkSource(worktree, out); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return merrors.Errorf("declared output %s was not created", out)
				}
				return merrors.Wrap(err, merrors.WithMessagef("output %s", out))
			}
			if err := copyTree(tree, out, staging); err != nil {
				return err
			}
		}
		var err error
		if m, err = manifestOfDir(staging); err != nil {
			return err
		}
		return keepOutputsOf(keep, staging, m)
	})
	if err != nil {
		return manifest.Manifest{}, err
	}
	return m, nil
}

// stagingPoll is how often a writer that waits for the lock of a target tries
// again.
const stagingPoll = 10 * time.Millisecond

// stagingDir is where the outputs are put together: tj-out/.tmp, on the same
// file system as tj-out/<target>, so that the staging directory can be renamed.
func stagingDir(projectDir string) string { return filepath.Join(projectDir, outDir, ".tmp") }

// stagingOf is the staging directory that goes with a lock file of stagingDir.
func stagingOf(lockFile string) string { return lockFile + ".d" }

// withStaging makes tj-out/<target> the directory that build fills in a staging
// directory, replacing the old outputs, with the lock of the target held: the
// processes that write the same target take turns, and a staging directory that
// a killed one left is removed when the lock is taken (and by cleanStaging when
// the target is not built again). The staging directory is gone when it returns,
// and the old outputs stay when build or anything else fails. A tj that has to
// wait for the lock says so on stderr. A ctx that is done stops the wait for the
// lock, and the work between its steps.
func withStaging(ctx context.Context, stderr io.Writer, projectDir, target string, build func(staging string) error) error {
	outRoot := filepath.Join(projectDir, outDir)
	if err := os.MkdirAll(outRoot, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	// Before anything is written under tj-out, so git never sees the outputs or the staging directory.
	if err := ensureIgnoreFile(outRoot); err != nil {
		return merrors.Wrap(err)
	}
	return tmputil.WriteNamed(ctx, stagingDir(projectDir), target, stagingPoll,
		func() {
			fmt.Fprintf(stderr, "tj: target %s: waiting for another tj to finish writing its outputs\n", target)
		},
		func(io.Writer) error { return nil },
		func(lockFile string) error {
			staging := stagingOf(lockFile)
			if err := os.RemoveAll(staging); err != nil { // what a killed writer left
				return merrors.Wrap(err)
			}
			if err := stagingMkdirErrHook.Apply(os.Mkdir(staging, 0o755)); err != nil {
				return merrors.Wrap(err)
			}
			defer os.RemoveAll(staging)
			if err := build(staging); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return merrors.Wrap(err)
			}
			// Everything is collected: from here on the new outputs replace the old ones.
			return replaceOutputs(staging, filepath.Join(outRoot, target))
		})
}

// cleanStaging removes the staging directories that killed processes left, and
// their lock files (said on stderr when that fails: it is not a reason to stop).
func cleanStaging(projectDir string, stderr io.Writer, now time.Time) {
	dir := stagingDir(projectDir)
	_, err := tmputil.RemoveDead(dir, now, tmpMinAge, func(lockFile string) error {
		return os.RemoveAll(stagingOf(lockFile))
	})
	if err = removeDeadErrHook.Apply(err); err != nil {
		fmt.Fprintf(stderr, "tj: cannot clean up %s: %v\n", dir, err)
	}
}

// replaceOutputs makes the staging directory the outputs dst (tj-out/<target>),
// removing the old ones.
func replaceOutputs(staging, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(renameErrHook.Apply(os.Rename(staging, dst)))
}

// keepOutputsOf calls keep, when there is one, with the collected outputs: the
// directory they are in (staging, before they are moved into tj-out) and their
// manifest.
func keepOutputsOf(keep func(dir string, m manifest.Manifest) error, dir string, m manifest.Manifest) error {
	if keep == nil {
		return nil
	}
	return keep(dir, m)
}

// manifestOfDir is the manifest of the files under dir, with their paths relative
// to it, as they were collected, and checked to have a key.
func manifestOfDir(dir string) (manifest.Manifest, error) {
	m, err := fskey.ManifestFromPaths(os.DirFS(dir), []string{"."})
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("cannot read its outputs"))
	}
	if _, err := m.Key(); err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("cannot make the key of its outputs"))
	}
	return m, nil
}

// ensureIgnoreFile makes git ignore the outputs of the build, so that no
// project has to remember to: tj-out/.gitignore holds a "*" (which also hides
// the file itself). A file that is already there is left as it is.
func ensureIgnoreFile(outRoot string) error {
	f, err := os.OpenFile(filepath.Join(outRoot, ".gitignore"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString("*\n")
	if err = ignoreWriteErrHook.Apply(err); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// checkSource checks that the declared path rel of root exists and that
// neither it nor a directory on the way to it is a symlink (symlinks are not
// supported yet; fs.WalkDir would follow one at the root).
func checkSource(root, rel string) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(sub)))
		if err != nil {
			return merrors.Wrap(err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return merrors.Errorf("%s is a symlink (symlinks are not supported yet)", sub)
		}
	}
	return nil
}

// copyPerm is the permission of a copy of a file: 0755 when the owner can
// execute it, and 0644 otherwise. That is all a key records (like git), so a
// file looks the same after a run and after a restore from the cache.
func copyPerm(mode fs.FileMode) fs.FileMode {
	if mode&0o100 != 0 {
		return 0o755
	}
	return 0o644
}

// copyTree copies the file or directory rel of src to the same relative path
// under dst. A file is 0755 if the owner can execute it and 0644 otherwise, as
// copyPerm says. Paths are slash-separated until they
// reach the filesystem. Directories are made when a file needs them, so a directory
// with no files in it is not copied. Symlinks are not supported yet.
func copyTree(src fs.FS, rel, dst string) error {
	return fs.WalkDir(src, rel, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return merrors.Wrap(err)
		}
		target := filepath.Join(dst, filepath.FromSlash(path))
		info, err := d.Info()
		if err = copyInfoErrHook.Apply(err); err != nil {
			return merrors.Wrap(err)
		}
		switch {
		case d.IsDir():
			// Not made here: a fileset has files only (like git), so a directory
			// exists when a file needs it.
			return nil
		case info.Mode().IsRegular():
			if err := copyMkdirErrHook.Apply(os.MkdirAll(filepath.Dir(target), 0o755)); err != nil {
				return merrors.Wrap(err)
			}
			if err := copyFile(src, path, target, copyPerm(info.Mode())); errors.Is(err, fs.ErrExist) {
				return merrors.Errorf("%s is given twice: two of the declared paths provide it", path)
			} else if err != nil {
				return merrors.Wrap(err)
			}
			return nil
		default:
			return merrors.Errorf("%s is not a regular file or a directory (symlinks are not supported yet)", path)
		}
	})
}

// copyFile copies the file rel of src to target with the given permissions,
// streaming it so that a large file does not have to fit in memory.
func copyFile(src fs.FS, rel, target string, perm fs.FileMode) error {
	in, err := src.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFile(target, in, perm)
}

// writeFile makes the file target with the bytes of r and the permissions perm
// (as they are, whatever the umask).
func writeFile(target string, r io.Reader, perm fs.FileMode) (err error) {
	// O_EXCL: two paths that give the same file are a mistake, not something to overwrite.
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err = copyOpenErrHook.Apply(err); err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}()
	_, err = io.Copy(out, r)
	if err = copyCopyErrHook.Apply(err); err != nil {
		return err
	}
	return os.Chmod(target, perm) // OpenFile applies the umask
}

package engine

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// Hooks that let tests make file operations fail where permissions cannot.
var (
	mkWorktreeErrHook   = testhooks.NewErrHook()
	stagingChmodErrHook = testhooks.NewErrHook()
	renameErrHook       = testhooks.NewErrHook()
	ignoreWriteErrHook  = testhooks.NewErrHook()
	copyInfoErrHook     = testhooks.NewErrHook()
	copyMkdirErrHook    = testhooks.NewErrHook()
	copyOpenErrHook     = testhooks.NewErrHook()
	copyCopyErrHook     = testhooks.NewErrHook()
)

// outDir is the directory of the project where the outputs of the targets
// are copied to, one directory per target.
const outDir = "tj-out"

// newWorktree makes the temporary directory an action runs in: a private
// directory made under tempDir (mode 0700, a unique name, so nothing is shared
// with other users of the machine) that holds the worktree. It returns the
// worktree and the function that removes everything.
func newWorktree(tempDir string) (worktree string, remove func() error, err error) {
	if tempDir == "" {
		return "", nil, merrors.New("Options.TempDir is empty")
	}
	root, err := os.MkdirTemp(tempDir, "tj-")
	if err != nil {
		return "", nil, merrors.Wrap(err)
	}
	remove = func() error { return removeTree(root) }
	worktree = filepath.Join(root, "worktree")
	if err := mkWorktreeErrHook.Apply(os.Mkdir(worktree, 0o755)); err != nil {
		_ = remove()
		return "", nil, merrors.Wrap(err)
	}
	return worktree, remove, nil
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
// <projectDir>/tj-out/<target>/. The new outputs are put together next to the
// old ones and then moved into place, so a failure leaves what an earlier run
// produced, and a success replaces it completely.
func extractOutputs(worktree, projectDir, target string, outputs []string) error {
	outRoot := filepath.Join(projectDir, outDir)
	dst := filepath.Join(outRoot, target)
	if len(outputs) == 0 {
		return merrors.Wrap(os.RemoveAll(dst))
	}
	if err := os.MkdirAll(outRoot, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	// Before anything is written under tj-out, so git never sees the outputs or the staging directory.
	if err := ensureIgnoreFile(outRoot); err != nil {
		return merrors.Wrap(err)
	}
	staging, err := os.MkdirTemp(outRoot, "."+target+"-")
	if err != nil {
		return merrors.Wrap(err)
	}
	defer os.RemoveAll(staging)
	// MkdirTemp makes it 0700, and it becomes tj-out/<target>: make it like the directories below it.
	if err := stagingChmodErrHook.Apply(os.Chmod(staging, 0o755)); err != nil {
		return merrors.Wrap(err)
	}

	tree := os.DirFS(worktree)
	for _, out := range outputs {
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
	// Everything is collected: from here on the new outputs replace the old ones.
	if err := os.RemoveAll(dst); err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(renameErrHook.Apply(os.Rename(staging, dst)))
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

// copyTree copies the file or directory rel of src to the same relative path
// under dst, keeping file permissions. Paths are slash-separated until they
// reach the filesystem. Symlinks are not supported yet.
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
			return merrors.Wrap(os.MkdirAll(target, 0o755))
		case info.Mode().IsRegular():
			if err := copyMkdirErrHook.Apply(os.MkdirAll(filepath.Dir(target), 0o755)); err != nil {
				return merrors.Wrap(err)
			}
			if err := copyFile(src, path, target, info.Mode().Perm()); errors.Is(err, fs.ErrExist) {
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
func copyFile(src fs.FS, rel, target string, perm fs.FileMode) (err error) {
	in, err := src.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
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
	_, err = io.Copy(out, in)
	if err = copyCopyErrHook.Apply(err); err != nil {
		return err
	}
	return os.Chmod(target, perm) // OpenFile applies the umask
}

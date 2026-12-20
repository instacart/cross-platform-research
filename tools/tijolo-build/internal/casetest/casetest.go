//go:build !notest

// Package casetest runs integration test cases against the engine.
//
// A case is a directory with an input/ directory (the project the engine is
// run on), an output/ directory (golden files) and a case.yml that says what
// the run must produce: the paths listed in outputs_matching must exist
// afterwards with the same content as the golden file with the same path. A
// golden file that case.yml does not list is an error, and so is an input
// file that the run edits, deletes or whose permissions it changes. A file
// the run creates that is neither an input, nor listed in outputs_matching,
// nor covered by ignore is an error too. The engine never runs on the case
// itself: input/ is copied into a fresh temporary directory first.
//
// RunCases runs each case once, without a cache. RunCasesWarm runs it twice in
// the same directory with a cache, cold and then warm, and checks that the
// second run gives the same result without running a command again.
package casetest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

// Hooks that tests use to make the harness's own failure paths happen.
var (
	// Reading the input of a case while copying it to the run directory.
	copyWalkErrHook  = testhooks.NewErrHook()
	copyInfoErrHook  = testhooks.NewErrHook()
	copyMkdirErrHook = testhooks.NewErrHook()
	copyReadErrHook  = testhooks.NewErrHook()
	copyWriteErrHook = testhooks.NewErrHook()
	// Looking for golden files nobody listed.
	walkErrHook = testhooks.NewErrHook()
	// Comparing one listed file.
	readGoldenErrHook = testhooks.NewErrHook()
	readOutputErrHook = testhooks.NewErrHook()
	// Checking the inputs and looking for unexpected files.
	readInputErrHook        = testhooks.NewErrHook()
	checkInputsWalkHook     = testhooks.NewErrHook()
	listInputsWalkHook      = testhooks.NewErrHook()
	unexpectedFilesWalkHook = testhooks.NewErrHook()
	// reportErrorfHook replaces the function RunCases uses to report a
	// failure to find the cases, so that a test can observe it instead of
	// failing. By default it is t.Errorf.
	reportErrorfHook = testhooks.NewValueHook[func(format string, args ...any)]()
)

// T is the part of *testing.T that RunCase uses. It is an interface so that
// the harness itself can be tested with a recorder.
type T interface {
	Helper()
	Errorf(format string, args ...any)
	TempDir() string
}

// RunFunc is the engine under test.
type RunFunc func(ctx context.Context, o engine.Options) engine.Result

// Discover returns the names of the cases in dir: its subdirectories, sorted,
// except the ones whose name starts with "." or "_" (reserved for shared
// files). Symlinks are not followed: a symlink to a directory is not a case.
// It is an error for dir to hold no case at all, so that an empty or
// misspelled directory cannot make a test pass silently.
func Discover(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, merrors.Wrap(err, merrors.WithMessagef("cannot list the cases in %s", dir))
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "_") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, merrors.Errorf("no cases found in %s", dir)
	}
	sort.Strings(names)
	return names, nil
}

// RunCases runs every case found in dir as a parallel subtest named after
// its directory, so that one case can be run with
// go test -run 'TestName/case-name'.
func RunCases(t *testing.T, dir string, run RunFunc) {
	t.Helper()
	runCasesWith(t, dir, run, RunCase)
}

// runCasesWith is RunCases with the function that runs one case.
func runCasesWith(t *testing.T, dir string, run RunFunc, runOne func(T, string, RunFunc)) {
	t.Helper()
	names, err := Discover(dir)
	if err != nil {
		errorf := reportErrorfHook.Apply(t.Errorf)
		errorf("%+v", err)
		return
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runOne(t, filepath.Join(dir, name), run)
		})
	}
}

// RunCase runs the case in caseDir: it reads case.yml, copies
// caseDir/input to a temporary directory, runs the engine there and checks
// the result against case.yml. Problems are reported with t.Errorf.
func RunCase(t T, caseDir string, run RunFunc) { runCase(t, caseDir, run, false) }

// RunCaseWarm is RunCase with a cache directory, and a second run. The engine
// is run twice in the same directory, with the same cache, environment and
// temporary directory: cold, and then warm. The first run is checked as
// RunCase does. The second must give the same exit code and the same files,
// and when the first run succeeded it must not have run a command again (every
// target is answered by the cache): none of the lines the engine prints for a
// command, "name | text", may be in its output.
func RunCaseWarm(t T, caseDir string, run RunFunc) { runCase(t, caseDir, run, true) }

func runCase(t T, caseDir string, run RunFunc, warm bool) {
	t.Helper()
	inputDir := filepath.Join(caseDir, "input")
	outputDir := filepath.Join(caseDir, "output")
	c, err := loadCase(caseDir)
	if err != nil {
		t.Errorf("%+v", err)
		return
	}
	if !isDir(inputDir) {
		t.Errorf("case %s has no input directory", caseDir)
		return
	}
	// output/ holds golden files: it is needed only when the case lists some.
	hasOutputDir := isDir(outputDir)
	if !hasOutputDir && len(c.OutputsMatching) > 0 {
		t.Errorf("case %s has no output directory, which its outputs_matching needs", caseDir)
		return
	}

	workDir := t.TempDir()
	if err := copyTree(inputDir, workDir); err != nil {
		t.Errorf("cannot prepare the case: %+v", err)
		return
	}

	opts := engine.Options{Dir: workDir, Args: c.Args, TempDir: t.TempDir(), Env: controlledEnv(t.TempDir())}
	if warm {
		opts.CacheDir = t.TempDir()
	}
	var stdout, stderr bytes.Buffer
	opts.Stdout, opts.Stderr = &stdout, &stderr
	res := run(context.Background(), opts)
	wantCode := 0
	if c.ExitCode != nil {
		wantCode = *c.ExitCode
	}
	// What the engine printed, with the run directory (different every time) written as $DIR.
	gotStdout := strings.ReplaceAll(stdout.String(), workDir, "$DIR")
	gotStderr := strings.ReplaceAll(stderr.String(), workDir, "$DIR")
	if res.ExitCode != wantCode {
		t.Errorf("the engine exited with code %d, want %d\nstdout: %s\nstderr: %s", res.ExitCode, wantCode, gotStdout, gotStderr)
	}
	checkText(t, "stdout", c.Stdout, gotStdout)
	checkText(t, "stderr", c.Stderr, gotStderr)
	checkFiles(t, c, inputDir, outputDir, workDir)
	if hasOutputDir {
		checkNoUnusedGoldens(t, outputDir, listedOf(c))
	}
	if warm {
		checkWarmRun(t, c, res.ExitCode, run, opts, inputDir, outputDir, workDir)
	}
}

// listedOf is the set of the paths that c lists in outputs_matching.
func listedOf(c Case) map[string]bool {
	listed := map[string]bool{}
	for _, rel := range c.OutputsMatching {
		listed[rel] = true
	}
	return listed
}

// checkFiles checks the project directory after a run: the inputs are as they
// were, every listed output has the content of its golden file, and no file
// is there that nobody listed.
func checkFiles(t T, c Case, inputDir, outputDir, workDir string) {
	t.Helper()
	checkInputsUnchanged(t, inputDir, workDir)
	for _, rel := range c.OutputsMatching {
		checkOutput(t, outputDir, workDir, rel)
	}
	checkNoUnexpectedFiles(t, inputDir, workDir, listedOf(c), append(slices.Clone(c.Ignore), alwaysIgnored...))
}

// commandLine is a line that the engine prints for the output of a command:
// the name of the target, a bar and the text.
var commandLine = regexp.MustCompile(`(?m)^[A-Za-z0-9_-]+ \| .*$`)

// secondRun is a T that says, in every problem it reports, that it was found by
// the second run, so that a problem of the first run that is still there is not
// taken for one of the cache.
type secondRun struct{ T }

func (s secondRun) Errorf(format string, args ...any) {
	s.T.Errorf("second run: "+format, args...)
}

// checkWarmRun runs the engine a second time with the same options (so the same
// cache, environment and temporary directory) and checks it: the same exit code
// as the first run (firstCode) and the same files, and, when the first run
// succeeded, no command run again.
func checkWarmRun(t T, c Case, firstCode int, run RunFunc, opts engine.Options, inputDir, outputDir, workDir string) {
	t.Helper()
	t = secondRun{t}
	var stdout, stderr bytes.Buffer
	opts.Stdout, opts.Stderr = &stdout, &stderr
	res := run(context.Background(), opts)
	if res.ExitCode != firstCode {
		t.Errorf("the engine exited with code %d, want %d (as the first run)\nstdout: %s\nstderr: %s", res.ExitCode, firstCode, stdout.String(), stderr.String())
	}
	if firstCode == 0 {
		if line := commandLine.FindString(stdout.String() + "\n" + stderr.String()); line != "" {
			t.Errorf("the engine ran a command again, although the first run succeeded and its cache was kept: %q", line)
		}
	}
	checkFiles(t, c, inputDir, outputDir, workDir)
}

// RunCasesWarm is RunCases that runs each case with RunCaseWarm.
func RunCasesWarm(t *testing.T, dir string, run RunFunc) {
	t.Helper()
	runCasesWith(t, dir, run, RunCaseWarm)
}

// checkNoUnusedGoldens reports every golden file of outputDir that case.yml
// does not list.
func checkNoUnusedGoldens(t T, outputDir string, listed map[string]bool) {
	t.Helper()
	err := walkErrHook.Apply(fs.WalkDir(os.DirFS(outputDir), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !listed[rel] {
			t.Errorf("unused golden file output/%s: it is not listed in case.yml", rel)
		}
		return nil
	}))
	if err != nil {
		t.Errorf("cannot compare the output: %+v", merrors.Wrap(err))
	}
}

// checkText checks what the engine printed on a stream against what the case
// expects, if it expects anything.
func checkText(t T, stream string, want *Text, got string) {
	t.Helper()
	if want == nil {
		return
	}
	if want.Equals != nil && got != *want.Equals {
		t.Errorf("%s differs\nwant: %q\n got: %q", stream, *want.Equals, got)
	}
	for _, s := range want.Contains {
		if !strings.Contains(got, s) {
			t.Errorf("%s does not contain %q\n%s: %q", stream, s, stream, got)
		}
	}
}

// controlledEnv is the environment the engine's commands get: nothing is
// inherited from the machine running the tests, so a case behaves the same
// on every machine. HOME is a directory of its own, outside the run
// directory, so what a command writes there is not taken for the output of
// the build.
func controlledEnv(homeDir string) []string {
	return []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + homeDir, "LC_ALL=C", "TZ=UTC"}
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// checkInputsUnchanged checks that every file of the case's input/ is still
// in the run directory with the content it had: running the engine must not
// edit or delete the project it is run on.
func checkInputsUnchanged(t T, inputDir, workDir string) {
	t.Helper()
	fsys := os.DirFS(inputDir)
	err := checkInputsWalkHook.Apply(fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want, err := fs.ReadFile(fsys, rel)
		if err = readInputErrHook.Apply(err); err != nil {
			return merrors.Wrap(err)
		}
		if link := symlinkIn(workDir, rel); link != "" {
			t.Errorf("input file %s was replaced by a symlink (%s) during the run", rel, link)
			return nil
		}
		path := filepath.Join(workDir, filepath.FromSlash(rel))
		got, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			t.Errorf("input file %s was deleted by the run", rel)
		case err != nil:
			t.Errorf("cannot read input file %s: %+v", rel, merrors.Wrap(err))
		case !bytes.Equal(got, want):
			t.Errorf("input file %s was changed by the run\nwant: %q\n got: %q", rel, want, got)
		default:
			wantInfo, wantErr := d.Info()
			gotInfo, gotErr := os.Stat(path)
			if wantErr == nil && gotErr == nil && wantInfo.Mode().Perm() != gotInfo.Mode().Perm() {
				t.Errorf("input file %s changed mode from %v to %v during the run", rel, wantInfo.Mode().Perm(), gotInfo.Mode().Perm())
			}
		}
		return nil
	}))
	if err != nil {
		t.Errorf("cannot check the inputs: %+v", merrors.Wrap(err))
	}
}

// alwaysIgnored are files that the engine creates by design in every project
// it builds, so no case has to mention them. A case can still list one in
// outputs_matching to check its content.
var alwaysIgnored = []string{"tj-out/.gitignore"}

// checkNoUnexpectedFiles reports every file (or symlink) of the run directory
// that is not an input, not listed and not under an ignored path. Empty
// directories are not files and are not reported.
func checkNoUnexpectedFiles(t T, inputDir, workDir string, listed map[string]bool, ignore []string) {
	t.Helper()
	allowed := map[string]bool{}
	for rel := range listed {
		allowed[rel] = true
	}
	inputs := os.DirFS(inputDir)
	err := listInputsWalkHook.Apply(fs.WalkDir(inputs, ".", func(rel string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			allowed[rel] = true
		}
		return err
	}))
	if err != nil {
		t.Errorf("cannot list the inputs: %+v", merrors.Wrap(err))
		return
	}
	err = unexpectedFilesWalkHook.Apply(fs.WalkDir(os.DirFS(workDir), ".", func(rel string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() && rel != "." && ignored(rel, ignore) {
			return fs.SkipDir // not looked at: it may be big or unreadable
		}
		if err != nil || d.IsDir() {
			return err
		}
		if !allowed[rel] && !ignored(rel, ignore) {
			t.Errorf("unexpected file %s: it is not an input and not listed in case.yml (list it in outputs_matching, or in ignore)", rel)
		}
		return nil
	}))
	if err != nil {
		t.Errorf("cannot look for unexpected files: %+v", merrors.Wrap(err))
	}
}

// ignored reports whether rel is one of the ignored paths or is under one.
func ignored(rel string, ignore []string) bool {
	for _, p := range ignore {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

// checkOutput checks that the file rel of the run directory has the content
// of the golden file with the same path in outputDir.
func checkOutput(t T, outputDir, workDir, rel string) {
	t.Helper()
	if link := symlinkIn(outputDir, rel); link != "" {
		t.Errorf("golden file output/%s is a symlink; symlinks are not supported yet", link)
		return
	}
	want, err := os.ReadFile(filepath.Join(outputDir, filepath.FromSlash(rel)))
	err = readGoldenErrHook.Apply(err)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Errorf("golden file output/%s not found", rel)
		return
	case err != nil:
		t.Errorf("cannot read golden file output/%s: %+v", rel, merrors.Wrap(err))
		return
	}
	if link := symlinkIn(workDir, rel); link != "" {
		t.Errorf("%s is a symlink; symlinks are not supported yet", link)
		return
	}
	got, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(rel)))
	err = readOutputErrHook.Apply(err)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Errorf("missing file %s", rel)
	case err != nil:
		t.Errorf("cannot read %s: %+v", rel, merrors.Wrap(err))
	case !bytes.Equal(got, want):
		t.Errorf("file %s differs\nwant: %q\n got: %q", rel, want, got)
	}
}

// symlinkIn returns the first component of rel (as a path relative to dir,
// with forward slashes) that is a symlink in dir, or "" if there is none.
// Checking every component matters: reading dir/rel would silently follow a
// symlinked directory in the middle of the path.
func symlinkIn(dir, rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(sub)))
		if err != nil {
			return ""
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return sub
		}
	}
	return ""
}

// copyTree copies the directory tree under src into the existing directory
// dst, keeping file permissions. Paths inside the tree are slash-separated;
// they become host paths only where dst is written.
func copyTree(src, dst string) error {
	fsys := os.DirFS(src)
	err := copyWalkErrHook.Apply(fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return merrors.Wrap(err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		info, err := d.Info()
		if err = copyInfoErrHook.Apply(err); err != nil {
			return merrors.Wrap(err)
		}
		switch {
		case d.IsDir():
			return merrors.Wrap(copyMkdirErrHook.Apply(os.MkdirAll(target, 0o755)))
		case info.Mode().IsRegular():
			data, err := fs.ReadFile(fsys, rel)
			if err = copyReadErrHook.Apply(err); err != nil {
				return merrors.Wrap(err)
			}
			// WriteFile applies the umask; Chmod makes the copy's mode exactly the input's.
			werr := os.WriteFile(target, data, info.Mode().Perm())
			if werr == nil {
				werr = os.Chmod(target, info.Mode().Perm())
			}
			return merrors.Wrap(copyWriteErrHook.Apply(werr))
		default:
			return merrors.Errorf("unsupported file type for %s", rel)
		}
	}))
	return merrors.Wrap(err, merrors.WithMessagef("cannot copy %s", src))
}

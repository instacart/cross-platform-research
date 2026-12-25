package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// stagingLeftovers lists what is in the staging directory of the project: the
// lock files and the staging directories of the writers that are at work, or that
// were killed. It is empty when no outputs are being written, and when the staging
// directory does not exist.
func stagingLeftovers(t *testing.T, projectDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(stagingDir(projectDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// outputDirs lists the directories that hold the outputs of targets in the tj-out
// of the project: what is there besides the ignore file and the staging directory.
func outputDirs(t *testing.T, projectDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(projectDir, outDir))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if e.Name() != ".gitignore" && e.Name() != filepath.Base(stagingDir(projectDir)) {
			names = append(names, e.Name())
		}
	}
	return names
}

// withCache gives o a cache directory (in its temporary directory) when it has
// no cache, so that a test about something else does not have to make one.
func withCache(o Options) Options {
	if o.CacheDir == "" && o.Store == nil && o.TempDir != "" {
		o.CacheDir = filepath.Join(o.TempDir, "cache")
	}
	return o
}

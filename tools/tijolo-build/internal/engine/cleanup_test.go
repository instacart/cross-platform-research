//go:build unix && !notest

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestCleanup(t *testing.T) {
	runsDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stderr bytes.Buffer
	AddSetup(t, func(t *testing.T) { stderr.Reset() })

	// otherMarker is the marker of the run that is doing the cleaning (the current run): not
	// one of the runs the tests make.
	otherMarker := func() string { return filepath.Join(runsDir(), "current"+markerSuffix) }
	// fakeRun makes a run in the runs directory: the directory <name> with an action in
	// it, and its marker <name>.json. It returns both paths.
	fakeRun := func(t *testing.T, name string, m runMarker) (dir, marker string) {
		t.Helper()
		if m.Format == "" {
			m.Format = markerFormat
		}
		if m.Started.IsZero() {
			m.Started = time.Now().UTC()
		}
		data, err := json.Marshal(m)
		require.NoError(t, err)
		dir = filepath.Join(runsDir(), name)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "1", "worktree"), 0o700))
		marker = dir + markerSuffix
		require.NoError(t, os.WriteFile(marker, data, 0o600))
		return dir, marker
	}
	// deadPID is the id of a process that has ended.
	deadPID := func(t *testing.T) int {
		t.Helper()
		cmd := exec.Command("true")
		require.NoError(t, cmd.Run())
		return cmd.Process.Pid
	}
	clean := func(current string) { cleanOldRuns(runsDir(), current, &stderr) }

	t.Run("the run of a process that is gone is removed, with its marker, and one that is alive is not", func(t *testing.T) {
		RunSetup(t)
		dead, deadMarker := fakeRun(t, "dead", runMarker{PID: deadPID(t)})
		alive, aliveMarker := fakeRun(t, "alive", runMarker{PID: os.Getpid()})

		clean(otherMarker())

		assert.NoDirExists(t, dead)
		assert.NoFileExists(t, deadMarker)
		assert.DirExists(t, alive)
		assert.FileExists(t, aliveMarker)
		assert.Empty(t, stderr.String())
	})

	t.Run("the current run is never removed, whatever its marker says", func(t *testing.T) {
		RunSetup(t)
		current, currentMarker := fakeRun(t, "current", runMarker{PID: deadPID(t)})

		clean(currentMarker)

		assert.DirExists(t, current)
		assert.FileExists(t, currentMarker)
	})

	t.Run("a kept run stays for ever, even though its process is gone", func(t *testing.T) {
		RunSetup(t)
		kept, keptMarker := fakeRun(t, "kept", runMarker{PID: deadPID(t), Keep: true})

		clean(otherMarker())

		assert.DirExists(t, kept)
		assert.FileExists(t, keptMarker)
		assert.Empty(t, stderr.String())
	})

	t.Run("a marker whose directory is gone is removed when its process is gone, and left when it is alive", func(t *testing.T) {
		RunSetup(t)
		// a process that died between making the marker and the directory
		deadDir, deadMarker := fakeRun(t, "dead", runMarker{PID: deadPID(t)})
		require.NoError(t, os.RemoveAll(deadDir))
		// a process that is making its directory right now
		aliveDir, aliveMarker := fakeRun(t, "alive", runMarker{PID: os.Getpid()})
		require.NoError(t, os.RemoveAll(aliveDir))

		clean(otherMarker())

		assert.NoFileExists(t, deadMarker)
		assert.FileExists(t, aliveMarker, "a run that is being made has its marker first")
	})

	t.Run("a marker of a format this version does not know, or that is not JSON, is not judged", func(t *testing.T) {
		RunSetup(t)
		write := func(name, content string) string {
			dir := filepath.Join(runsDir(), name)
			require.NoError(t, os.Mkdir(dir, 0o700))
			require.NoError(t, os.WriteFile(dir+markerSuffix, []byte(content), 0o600))
			return dir
		}
		pid := strconv.Itoa(deadPID(t))
		future := write("future", `{"format": "v2", "pid": `+pid+`}`)
		unversioned := write("unversioned", `{"pid": `+pid+`}`)
		garbled := write("garbled", "not json")
		unmarked := filepath.Join(runsDir(), "unmarked")
		require.NoError(t, os.MkdirAll(filepath.Join(unmarked, "1"), 0o700))

		clean(otherMarker())

		for _, dir := range []string{future, unversioned, garbled, unmarked} {
			assert.DirExists(t, dir)
		}
		assert.Empty(t, stderr.String(), "runs this version does not know are ignored, not reported")
	})

	t.Run("a file named just .json is not a marker, and no run is removed because of it", func(t *testing.T) {
		RunSetup(t)
		live, liveMarker := fakeRun(t, "live", runMarker{PID: os.Getpid()})
		stray := filepath.Join(runsDir(), markerSuffix)
		data, err := json.Marshal(runMarker{Format: markerFormat, PID: deadPID(t), Started: time.Now()})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(stray, data, 0o600))

		clean(otherMarker())

		assert.DirExists(t, live, "the runs next to the stray file are untouched")
		assert.FileExists(t, liveMarker)
		assert.FileExists(t, stray)
		assert.Empty(t, stderr.String())
	})

	t.Run("a run with read-only directories inside is removed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permissions do not apply to root")
		}
		RunSetup(t)
		dead, deadMarker := fakeRun(t, "dead", runMarker{PID: deadPID(t)})
		require.NoError(t, os.MkdirAll(filepath.Join(dead, "1", "ro"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dead, "1", "ro", "f"), nil, 0o644))
		require.NoError(t, os.Chmod(filepath.Join(dead, "1", "ro"), 0o500))

		clean(otherMarker())

		assert.NoDirExists(t, dead)
		assert.NoFileExists(t, deadMarker)
		assert.Empty(t, stderr.String(), "no failure to remove it")
	})

	t.Run("files in the runs directory are left alone", func(t *testing.T) {
		RunSetup(t)
		file := filepath.Join(runsDir(), "notes.txt")
		require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))

		clean(otherMarker())

		assert.FileExists(t, file)
	})

	t.Run("a run that cannot be removed is reported and keeps its marker, and the loop goes on", func(t *testing.T) {
		RunSetup(t)
		pid := deadPID(t)
		first, firstMarker := fakeRun(t, "a", runMarker{PID: pid})
		second, secondMarker := fakeRun(t, "b", runMarker{PID: pid})
		removeOldRunErrHook.WithError(errors.New("busy")).SetupInTest(t)

		clean(otherMarker())

		assert.Contains(t, stderr.String(), "tj: cannot remove the old run "+first+": busy")
		assert.Contains(t, stderr.String(), "tj: cannot remove the old run "+second+": busy", "the failure of the first did not stop the second")
		assert.FileExists(t, firstMarker, "the marker goes last: the next cleanup finds the run again")
		assert.FileExists(t, secondMarker)
	})

	t.Run("a runs directory that cannot be read is not an error", func(t *testing.T) {
		RunSetup(t)

		cleanOldRuns(filepath.Join(runsDir(), "missing"), otherMarker(), &stderr)

		assert.Empty(t, stderr.String())
	})
}

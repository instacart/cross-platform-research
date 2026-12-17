//go:build unix && !notest

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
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
		if m.Host == "" {
			m.Host = thisHost() // the usual run is one of this machine
		}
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
		assert.Equal(t, "tj: removed 1 old run(s) of earlier builds\n", stderr.String())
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

	t.Run("a run of another machine is left alone, since its process id means nothing here", func(t *testing.T) {
		RunSetup(t)
		foreign, _ := fakeRun(t, "foreign", runMarker{PID: deadPID(t), Host: "another-host"})

		clean(otherMarker())

		assert.DirExists(t, foreign)
	})

	t.Run("a marker without a host (as an earlier version wrote it) is left alone", func(t *testing.T) {
		RunSetup(t)
		hostless := filepath.Join(runsDir(), "hostless")
		require.NoError(t, os.Mkdir(hostless, 0o700))
		require.NoError(t, os.WriteFile(hostless+markerSuffix, []byte(`{"format": "run/v1", "pid": `+strconv.Itoa(deadPID(t))+`, "started": "2026-12-01T00:00:00Z"}`), 0o600))

		clean(otherMarker())

		assert.DirExists(t, hostless, "no host is not this machine's name, so its process id is not judged")
	})

	t.Run("a machine that cannot read its own name takes a hostless marker for its own", func(t *testing.T) {
		RunSetup(t)
		hostnameHook.WithValue("").SetupInTest(t)
		hostless := filepath.Join(runsDir(), "hostless")
		require.NoError(t, os.Mkdir(hostless, 0o700))
		require.NoError(t, os.WriteFile(hostless+markerSuffix, []byte(`{"format": "run/v1", "pid": `+strconv.Itoa(deadPID(t))+`, "started": "2026-12-01T00:00:00Z"}`), 0o600))

		clean(otherMarker())

		assert.NoDirExists(t, hostless, "a known limitation: an unreadable name matches only another unreadable one")
	})

	t.Run("the name of the machine is what the marker is compared with", func(t *testing.T) {
		RunSetup(t)
		hostnameHook.WithValue("this-container").SetupInTest(t)
		mine, _ := fakeRun(t, "mine", runMarker{PID: deadPID(t), Host: "this-container"})
		theirs, _ := fakeRun(t, "theirs", runMarker{PID: deadPID(t), Host: "another-container"})

		clean(otherMarker())

		assert.NoDirExists(t, mine)
		assert.DirExists(t, theirs)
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
		future := write("future", `{"format": "run/v2", "pid": `+pid+`, "host": "`+thisHost()+`"}`)
		unversioned := write("unversioned", `{"pid": `+pid+`, "host": "`+thisHost()+`"}`)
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
		assert.Equal(t, "tj: removed 1 old run(s) of earlier builds\n", stderr.String(), "no failure to remove it")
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
		assert.NotContains(t, stderr.String(), "old run(s) of earlier builds", "nothing was removed, so no summary")
		assert.FileExists(t, firstMarker, "the marker goes last: the next cleanup finds the run again")
		assert.FileExists(t, secondMarker)
	})

	t.Run("it says how many old runs it removed, and nothing when it removed none", func(t *testing.T) {
		RunSetup(t)
		pid := deadPID(t)
		fakeRun(t, "a", runMarker{PID: pid})
		fakeRun(t, "b", runMarker{PID: pid})
		alive, _ := fakeRun(t, "alive", runMarker{PID: os.Getpid()})

		clean(otherMarker())
		assert.Equal(t, "tj: removed 2 old run(s) of earlier builds\n", stderr.String())

		stderr.Reset()
		clean(otherMarker())
		assert.Empty(t, stderr.String())
		assert.DirExists(t, alive)
	})

	t.Run("a run whose marker another build removed first is not counted again", func(t *testing.T) {
		RunSetup(t)
		dead, _ := fakeRun(t, "dead", runMarker{PID: deadPID(t)})
		// the hook makes the removal of the marker report that it was already gone, as when another
		// build that finished at the same time removed it between this one reading it and removing it
		removeMarkerErrHook.WithError(fs.ErrNotExist).SetupInTest(t)

		clean(otherMarker())

		assert.NoDirExists(t, dead)
		assert.Empty(t, stderr.String(), "nothing failed, and this build did not remove the run, so it does not say it did")
	})

	t.Run("removeMarker", func(t *testing.T) {
		t.Run("a marker that is already gone is not an error (two builds that finish together)", func(t *testing.T) {
			RunSetup(t)

			removed, err := removeMarker(filepath.Join(runsDir(), "gone.json"))

			assert.NoError(t, err)
			assert.False(t, removed, "it was not there, so this call did not remove it")
		})

		t.Run("a failure to remove a marker names it", func(t *testing.T) {
			RunSetup(t)
			path := filepath.Join(runsDir(), "a.json")
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			removeMarkerErrHook.WithError(errors.New("busy")).SetupInTest(t)

			removed, err := removeMarker(path)

			require.Error(t, err)
			assert.False(t, removed)
			assert.Contains(t, err.Error(), "cannot remove the marker "+path)
			assert.Contains(t, err.Error(), "busy")
		})
	})

	t.Run("a runs directory that cannot be read is not an error", func(t *testing.T) {
		RunSetup(t)

		cleanOldRuns(filepath.Join(runsDir(), "missing"), otherMarker(), &stderr)

		assert.Empty(t, stderr.String())
	})
}

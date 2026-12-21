package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// removeOldRunErrHook lets a test make the removal of an old run fail.
var removeOldRunErrHook = testhooks.NewErrHook()

// readMarker reads the marker file at path. ok is false when it cannot be read or
// is not a marker of a format this tj knows: such a run is not ours to judge.
func readMarker(path string) (marker runMarker, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &marker) != nil || marker.Format != markerFormat {
		return runMarker{}, false
	}
	return marker, true
}

// cleanOldRuns removes, from the runs directory of the user, the runs that nobody
// can need any more: the runs of tj processes of this machine that are gone
// (killed or crashed before they could remove their run) and that were not made
// with --keep. Everything in that directory is tj's, so every .json file in it is
// the marker of a run; the directory of the run (<random>) is removed first and
// the marker (<random>.json) last, so a cleanup that stops half way is finished
// by the next one. The current run is not touched. Everything else is left
// alone: runs kept with --keep (the user removes those), runs of a process that
// is still alive, runs of another machine or container (a process id means
// nothing here), a marker of a format this tj does not know, and a directory
// that has no marker. It runs at the end of a build; when it removed some runs it
// says how many on w, and a failure to remove one is reported and does not stop
// the others.
func cleanOldRuns(runsDir, current string, w io.Writer) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		marker := filepath.Join(runsDir, e.Name())
		// (a file named just ".json" would give the runs directory itself as its run: not a marker of tj)
		if e.Name() == markerSuffix || e.IsDir() || !strings.HasSuffix(marker, markerSuffix) || marker == current || !runIsDead(marker) {
			continue
		}
		dir := strings.TrimSuffix(marker, markerSuffix)
		err := removeOldRunErrHook.Apply(store.RemoveAll(dir))
		markerWasThere := false
		if err == nil {
			markerWasThere, err = removeMarker(marker) // last: while the marker is there, the run can be found again
		}
		if err != nil {
			fmt.Fprintf(w, "tj: cannot remove the old run %s: %v\n", dir, err)
			continue
		}
		if markerWasThere { // another build that finished at the same time may have removed it already
			removed++
		}
	}
	if removed > 0 {
		fmt.Fprintf(w, "tj: removed %d old run(s) of earlier builds\n", removed)
	}
}

// removeMarkerErrHook lets a test make the removal of a marker fail.
var removeMarkerErrHook = testhooks.NewErrHook()

// removeMarker removes the marker of a run, and says whether it was there. A
// marker that is already gone is not an error: two builds that finish together can
// both find the same dead run, and the second has nothing left to do. A real
// failure names the marker.
func removeMarker(path string) (removed bool, err error) {
	err = removeMarkerErrHook.Apply(os.Remove(path))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, merrors.Wrap(err, merrors.WithMessagef("cannot remove the marker %s", path))
	}
}

// runIsDead reports whether the marker file is the marker of a run of a tj
// process of this machine that is gone and that was not kept.
func runIsDead(markerPath string) bool {
	marker, ok := readMarker(markerPath)
	// A marker that does not name this machine is not judged: a process id means
	// nothing on another machine.
	if !ok || marker.Keep || marker.Host != thisHost() {
		return false
	}
	return !pidAlive(marker.PID)
}

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/instacart/go-testhooks/testhooks"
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
// can need any more: the runs of tj processes that are gone (killed or crashed
// before they could remove their run) and that were not made with --keep.
// Everything in that directory is tj's, so every .json file in it is the marker
// of a run; the directory of the run (<random>) is removed first and the marker
// (<random>.json) last, so a cleanup that stops half way is finished by the next
// one. The current run is not touched. Everything else is left alone: runs kept
// with --keep (the user removes those), runs of a process that is still alive, a
// marker of a format this tj does not know, and a directory that has no marker.
// It runs at the end of a build; a failure to remove a run is reported and does
// not stop the others.
func cleanOldRuns(runsDir, current string, w io.Writer) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		marker := filepath.Join(runsDir, e.Name())
		// (a file named just ".json" would give the runs directory itself as its run: not a marker of tj)
		if e.Name() == markerSuffix || e.IsDir() || !strings.HasSuffix(marker, markerSuffix) || marker == current || !runIsDead(marker) {
			continue
		}
		dir := strings.TrimSuffix(marker, markerSuffix)
		err := removeOldRunErrHook.Apply(removeTree(dir))
		if err == nil {
			err = os.Remove(marker) // last: while the marker is there, the run can be found again
		}
		if err != nil {
			fmt.Fprintf(w, "tj: cannot remove the old run %s: %v\n", dir, err)
		}
	}
}

// runIsDead reports whether the marker file is the marker of a run of a tj
// process that is gone and that was not kept.
func runIsDead(markerPath string) bool {
	marker, ok := readMarker(markerPath)
	if !ok || marker.Keep {
		return false
	}
	return !pidAlive(marker.PID)
}

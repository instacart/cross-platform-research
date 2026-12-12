package engine

import (
	"time"

	"github.com/instacart/go-testhooks/testhooks"
)

// nowHook lets a test pick the time a run starts at.
var nowHook = testhooks.NewValueHook[time.Time]()

// markerFormat is the version of the marker, a string so that it reads as a
// version. The only one so far is "v1". A reader that does not know the version
// of a marker, or cannot read the marker at all (a tj killed while writing it, or
// one that is just starting), should leave its run alone.
const markerFormat = "v1"

// runMarker is the content of the marker of a run, <random>.json next to its
// directory.
type runMarker struct {
	// Format is the version of the marker (markerFormat).
	Format string `json:"format"`
	// PID is the id of the tj process that made the run.
	PID int `json:"pid"`
	// Keep says the run was made with --keep: its worktrees stay on purpose.
	Keep bool `json:"keep"`
	// Started is when the run was made (UTC). It is there for people looking at
	// a run; nothing is decided by it.
	Started time.Time `json:"started"`
}

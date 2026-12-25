package engine

import (
	"os"
	"time"

	"github.com/instacart/go-testhooks/testhooks"
)

// nowHook lets a test pick the time a run starts at.
var nowHook = testhooks.NewValueHook[time.Time]()

// hostnameHook lets a test pretend to run on another machine (or in another
// container).
var hostnameHook = testhooks.NewValueHook[string]()

// thisHost is the name of the machine (or container) tj runs on, "" when it
// cannot be read.
func thisHost() string {
	name, _ := os.Hostname()
	return hostnameHook.Apply(name)
}

// markerFormat is the format of the marker: the type of the document and its
// version in one string. The only one so far is "run/v1". A reader that does not
// know the format of a marker, or cannot read the marker at all (a tj killed
// while writing it, or one that is just starting), should leave its run alone.
const markerFormat = "run/v1"

// runMarker is the content of the marker of a run, <random>.json next to its
// directory.
type runMarker struct {
	// Format is the format of the marker (markerFormat).
	Format string `json:"format"`
	// PID is the id of the tj process that made the run.
	PID int `json:"pid"`
	// Keep says the run was made with --keep: its worktrees stay on purpose.
	Keep bool `json:"keep"`
	// Host is the machine (or container) the process ran on: a process id means
	// nothing on another one, which can share this directory (a container that
	// shares /tmp, a network folder).
	Host string `json:"host,omitempty"`
	// Started is when the run was made (UTC). It is there for people looking at
	// a run; nothing is decided by it.
	Started time.Time `json:"started"`
}

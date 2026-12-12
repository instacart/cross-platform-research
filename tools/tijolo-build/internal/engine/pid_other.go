//go:build !unix

package engine

// pidAlive cannot tell on systems without Unix signals, so every run counts as
// alive and nothing is removed as dead there (builds do not run on those
// systems yet).
func pidAlive(int) bool { return true }

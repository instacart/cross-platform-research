//go:build !unix

package engine

import (
	"context"
	"os/exec"
)

// killGroupOnCancel does nothing on systems without Unix process groups: only
// the shell is killed when the command is cancelled.
func killGroupOnCancel(*exec.Cmd, context.Context) (finished func()) { return func() {} }

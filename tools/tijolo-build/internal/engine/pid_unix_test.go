//go:build unix && !notest

package engine

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPID(t *testing.T) {
	t.Run("pidAlive", func(t *testing.T) {
		t.Run("is true for this process", func(t *testing.T) {
			assert.True(t, pidAlive(os.Getpid()))
		})

		t.Run("is false for a process that has ended", func(t *testing.T) {
			cmd := exec.Command("true")
			require.NoError(t, cmd.Run())

			assert.False(t, pidAlive(cmd.Process.Pid))
		})

		t.Run("is true for a process of another user (init)", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root can signal everything, so there is no other user's process to see")
			}

			assert.True(t, pidAlive(1), "EPERM means it exists")
		})
	})
}

//go:build !notest

package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestRun(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	var env, args []string
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
		env = []string{"PATH=/usr/bin:/bin"}
		args = nil
	})
	run := func() Result {
		return Run(context.Background(), Options{Dir: dir(), Args: args, TempDir: t.TempDir(), Env: env, Stdout: &stdout, Stderr: &stderr})
	}
	write := func(t *testing.T, name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), name), []byte(content), 0o644))
	}
	read := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir(), name))
		require.NoError(t, err)
		return string(data)
	}

	t.Run("runs the targets in the order of the file", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: zebra, kind: exec, command: "echo zebra"}
  - {name: apple, kind: exec, command: "echo apple"}
`)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "zebra | zebra\napple | apple\n", stdout.String())
	})

	t.Run("a target runs after the targets whose outputs it uses, and gets them", func(t *testing.T) {
		RunSetup(t)
		write(t, "words.txt", "hello\n")
		write(t, "tijolo-build.yml", `targets:
  - {name: count, kind: exec, inputs: [":upper"], command: "wc -c < upper.txt > count.txt", outputs: [count.txt]}
  - {name: upper, kind: exec, inputs: [words.txt], command: "tr a-z A-Z < words.txt > upper.txt", outputs: [upper.txt]}
`)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "HELLO\n", read(t, "tj-out/upper/upper.txt"))
		assert.Equal(t, "6\n", read(t, "tj-out/count/count.txt"))
	})

	t.Run("a failing target stops the run, so the targets that use it do not run", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: gen, kind: exec, command: "exit 2", outputs: [o]}
  - {name: user, kind: exec, inputs: [":gen"], command: "echo ran > ran", outputs: [ran]}
`)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "target gen failed: exit status 2")
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "user"))
	})

	t.Run("target names on the command line select targets and what they use", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: one, kind: exec, command: "echo one >&2; echo 1 > o", outputs: [o]}
  - {name: two, kind: exec, inputs: [":one"], command: "echo two >&2; echo 2 > o2", outputs: [o2]}
  - {name: other, kind: exec, command: "echo other >&2; echo x > o3", outputs: [o3]}
`)
		args = []string{"build", ":two"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "one | one\ntwo | two\n", stderr.String())
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "other"))
	})

	t.Run("list prints the targets in the order they run in and runs nothing", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: app, kind: exec, inputs: [":lib"], command: "exit 1", outputs: [app]}
  - {name: lib, kind: exec, command: "exit 1", outputs: [lib]}
`)
		args = []string{"list"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, ":lib  exec  outputs lib\n:app  exec  uses :lib  outputs app\n", stdout.String())
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out"))
	})

	t.Run("an unknown target and a mistake on the command line are exit code 2, with the usage", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")

		args = []string{"build", ":nope"}
		assert.Equal(t, 2, run().ExitCode)
		assert.Contains(t, stderr.String(), `tj: no target ":nope"`)
		assert.Contains(t, stderr.String(), "usage: tj")

		stderr.Reset()
		args = []string{"frobnicate"}
		assert.Equal(t, 2, run().ExitCode)
		assert.Contains(t, stderr.String(), `unknown command "frobnicate"`)
	})

	t.Run("help prints the usage on stdout and needs no configuration", func(t *testing.T) {
		RunSetup(t)
		args = []string{"help"}

		assert.Equal(t, 0, run().ExitCode)
		assert.Equal(t, usage, stdout.String())
		assert.Empty(t, stderr.String())
	})

	t.Run("a failing command stops the run and names its target", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: fine, kind: exec, command: "echo fine > fine", outputs: [fine]}
  - {name: boom, kind: exec, command: "echo oops >&2; exit 3"}
  - {name: never, kind: exec, command: "echo never > never", outputs: [never]}
`)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "oops")
		assert.Contains(t, stderr.String(), "tj: target boom failed: exit status 3")
		assert.Equal(t, "fine\n", read(t, "tj-out/fine/fine"))
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "never"))
	})

	t.Run("a problem with the configuration is reported and nothing runs", func(t *testing.T) {
		RunSetup(t)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "tj: no tijolo-build.yml in "+dir())
	})
}

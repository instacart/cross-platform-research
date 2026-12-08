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
	var env []string
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
		env = []string{"PATH=/usr/bin:/bin"}
	})
	run := func() Result {
		return Run(context.Background(), Options{Dir: dir(), TempDir: t.TempDir(), Env: env, Stdout: &stdout, Stderr: &stderr})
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
		assert.Equal(t, "zebra\napple\n", stdout.String())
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

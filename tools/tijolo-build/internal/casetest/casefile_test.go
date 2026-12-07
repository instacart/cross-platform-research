//go:build !notest

package casetest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestCaseFile(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	write := func(t *testing.T, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "case.yml"), []byte(content), 0o644))
	}

	t.Run("reads outputs_matching", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\n  - sub/dir/c.txt\n")
		c, err := loadCase(dir())
		require.NoError(t, err)
		assert.Equal(t, []string{"b", "sub/dir/c.txt"}, c.OutputsMatching)
	})

	t.Run("a missing file is an error", func(t *testing.T) {
		RunSetup(t)
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "has no case.yml")
	})

	t.Run("a failure to read the file is reported with a stack trace", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\n")
		// A plain error has no stack: the one shown must come from loadCase.
		readCaseErrHook.WithError(errors.New("io error")).SetupInTest(t)
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, fmt.Sprintf("%+v", err), "io error")
		assert.Contains(t, fmt.Sprintf("%+v", err), "casefile.go")
	})

	t.Run("reads args and exit_code", func(t *testing.T) {
		RunSetup(t)
		write(t, "args: [build, ':x']\nexit_code: 2\n")
		c, err := loadCase(dir())
		require.NoError(t, err)
		assert.Equal(t, []string{"build", ":x"}, c.Args)
		require.NotNil(t, c.ExitCode)
		assert.Equal(t, 2, *c.ExitCode)
	})

	t.Run("reads stdout and stderr", func(t *testing.T) {
		RunSetup(t)
		write(t, "stdout:\n  equals: \"hello\\n\"\nstderr:\n  contains: [a, b]\n")
		c, err := loadCase(dir())
		require.NoError(t, err)
		require.NotNil(t, c.Stdout)
		require.NotNil(t, c.Stderr)
		require.NotNil(t, c.Stdout.Equals)
		assert.Equal(t, "hello\n", *c.Stdout.Equals)
		assert.Equal(t, []string{"a", "b"}, c.Stderr.Contains)
	})

	t.Run("stdout or stderr without equals or contains, or with an empty string, is an error", func(t *testing.T) {
		for name, tc := range map[string]struct{ content, want string }{
			"nothing set":    {"exit_code: 0\nstdout: {}\n", "stdout needs equals or contains"},
			"null value":     {"exit_code: 0\nstdout:\n", "stdout has no value"},
			"null stderr":    {"exit_code: 0\nstderr: null\n", "stderr has no value"},
			"empty contains": {"stderr:\n  contains: [\"\"]\n", "stderr contains an empty string"},
			"unknown key":    {"stdout:\n  equal: x\n", "field equal not found"},
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, tc.content)
				_, err := loadCase(dir())
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("a key without a value is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "exit_code: 1\noutputs_matching:\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outputs_matching has no value")
		assert.Contains(t, err.Error(), "cannot read")
	})

	t.Run("an exit code outside 0 to 255 is an error", func(t *testing.T) {
		for _, code := range []string{"256", "-1"} {
			t.Run(code, func(t *testing.T) {
				RunSetup(t)
				write(t, "exit_code: "+code+"\n")
				_, err := loadCase(dir())
				require.Error(t, err)
				assert.Contains(t, err.Error(), "exit_code "+code)
			})
		}
	})

	t.Run("an empty file is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is empty")
	})

	t.Run("an unknown field is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matchin:\n  - b\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outputs_matchin")
	})

	t.Run("invalid yaml is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching: [b\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot read")
	})

	t.Run("paths must be clean, relative and use forward slashes", func(t *testing.T) {
		for _, bad := range []string{`""`, `/etc/passwd`, `../x`, `a/../b`, `./b`, `a//b`, `a\b`, `.`, `..`} {
			t.Run(bad, func(t *testing.T) {
				RunSetup(t)
				write(t, "outputs_matching:\n  - "+bad+"\n")
				_, err := loadCase(dir())
				require.Error(t, err)
				assert.Contains(t, err.Error(), "outputs_matching")
			})
		}
	})

	t.Run("a case that expects nothing is an error", func(t *testing.T) {
		for name, content := range map[string]string{"empty list": "outputs_matching: []\n", "no field": "{}\n", "only args": "args: [a]\n"} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, content)
				_, err := loadCase(dir())
				require.Error(t, err)
				assert.Contains(t, err.Error(), "expects nothing")
			})
		}
	})

	t.Run("a document that is not a mapping is an error", func(t *testing.T) {
		for name, content := range map[string]string{"a list": "- b\n", "a scalar": "just text\n"} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, content)

				_, err := loadCase(dir())

				require.Error(t, err)
				assert.Contains(t, err.Error(), "cannot read")
			})
		}
	})

	t.Run("a broken second YAML document is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\n---\n[\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid YAML after the first document")
	})

	t.Run("a second YAML document is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\n---\noutputs_matching:\n  - c\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "single YAML document")
	})

	t.Run("reads ignore and checks its paths", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\nignore:\n  - state\n  - log.txt\n")
		c, err := loadCase(dir())
		require.NoError(t, err)
		assert.Equal(t, []string{"state", "log.txt"}, c.Ignore)

		write(t, "outputs_matching:\n  - b\nignore:\n  - ../x\n")
		_, err = loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ignore")
	})

	t.Run("ignore: a duplicate or a path that covers a listed output is an error", func(t *testing.T) {
		for name, content := range map[string]string{
			"duplicate":     "outputs_matching:\n  - b\nignore:\n  - x\n  - x\n",
			"covers a file": "outputs_matching:\n  - dir/b\nignore:\n  - dir\n",
			"same file":     "outputs_matching:\n  - b\nignore:\n  - b\n",
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, content)
				_, err := loadCase(dir())
				require.Error(t, err)
				assert.Contains(t, err.Error(), "ignore")
			})
		}
	})

	t.Run("listing a path twice is an error", func(t *testing.T) {
		RunSetup(t)
		write(t, "outputs_matching:\n  - b\n  - b\n")
		_, err := loadCase(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "twice")
	})
}

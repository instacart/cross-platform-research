//go:build !notest

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

// summary describes the targets of a config as "name kind command".
func summary(cfg Config) []string {
	var out []string
	for _, target := range cfg.Targets {
		out = append(out, target.Name+" "+target.Kind+" "+target.Spec.(*execSpec).Command)
	}
	return out
}

func TestConfig(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	write := func(t *testing.T, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "tijolo-build.yml"), []byte(content), 0o644))
	}

	t.Run("reads the targets in the order of the file", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: zebra, kind: exec, command: a}\n  - {name: apple, kind: exec, command: b}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []string{"zebra exec a", "apple exec b"}, summary(cfg))
	})

	t.Run("names of letters, digits, - and _ are valid", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: build-all_2, kind: exec, command: x}\n  - {name: _private, kind: exec, command: y}\n  - {name: 9lives, kind: exec, command: z}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		require.Len(t, cfg.Targets, 3)
	})

	t.Run("a name that yaml reads as a number is text", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: 2024, kind: exec, command: x}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []string{"2024 exec x"}, summary(cfg))
	})

	t.Run("a target is preceded by the targets whose outputs it uses", func(t *testing.T) {
		RunSetup(t)
		write(t, `targets:
  - {name: app, kind: exec, command: x, inputs: [":lib"]}
  - {name: other, kind: exec, command: y}
  - {name: lib, kind: exec, command: z, outputs: [lib.out]}
`)

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		var names []string
		for _, target := range cfg.Targets {
			names = append(names, target.Name)
		}
		assert.Equal(t, []string{"lib", "app", "other"}, names)
	})

	t.Run("a path that only starts like another one is not inside it", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: a, kind: exec, command: x, inputs: [src, src2], outputs: [dist, dist2]}\n")

		_, err := loadConfig(dir())

		require.NoError(t, err)
	})

	t.Run("reads inputs and outputs", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: a, kind: exec, command: x, inputs: [src, 'f.txt'], outputs: [out/bin]}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		spec := cfg.Targets[0].Spec.(*execSpec)
		assert.Equal(t, []string{"src", "f.txt"}, spec.Inputs)
		assert.Equal(t, []string{"out/bin"}, spec.Outputs)
	})

	t.Run("reads a fileset, and a target that uses it comes after it", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: vet, kind: exec, command: x, inputs: [':src']}\n  - {name: src, kind: fileset, include: [cmd, go.mod]}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		require.Len(t, cfg.Targets, 2)
		assert.Equal(t, "src", cfg.Targets[0].Name)
		spec := cfg.Targets[0].Spec.(*filesetSpec)
		assert.Equal(t, []string{"cmd", "go.mod"}, spec.Include)
		assert.Equal(t, []string{"cmd", "go.mod"}, spec.outputs(), "what a fileset produces is the paths it names")
	})

	t.Run("reads a fetch, and a target that uses it comes after it", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: use, kind: exec, command: x, inputs: [':go']}\n  - {name: go, kind: fetch, url: 'https://example.com/go', sha256: '"+strings.Repeat("ab", 32)+"', path: bin/go, executable: true}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		require.Len(t, cfg.Targets, 2)
		assert.Equal(t, "go", cfg.Targets[0].Name)
		spec := cfg.Targets[0].Spec.(*fetchSpec)
		assert.Equal(t, "https://example.com/go", spec.URL)
		assert.True(t, spec.Executable)
		assert.Equal(t, []string{"bin/go"}, spec.outputs(), "what a fetch produces is its file")
	})

	t.Run("an exclude entry may be inside another one, or under tj-out", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: src, kind: fileset, include: [cmd], exclude: [cmd/a, cmd/a/b, tj-out/x]}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []string{"cmd/a", "cmd/a/b", "tj-out/x"}, cfg.Targets[0].Spec.(*filesetSpec).Exclude)
	})

	t.Run("a path inside another path of the same list is fine", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: a, kind: exec, command: x, inputs: [src, src/x.txt], outputs: [dist, dist/all.txt]}\n  - {name: s, kind: fileset, include: [cmd, cmd/tj]}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []string{"src", "src/x.txt"}, cfg.Targets[0].Spec.(*execSpec).Inputs)
		assert.Equal(t, []string{"cmd", "cmd/tj"}, cfg.Targets[1].Spec.(*filesetSpec).Include)
	})

	t.Run("anchors, aliases and merge keys can repeat settings across targets", func(t *testing.T) {
		RunSetup(t)
		write(t, `targets:
  - &base {name: a, kind: exec, command: one}
  - {<<: *base, name: b}
  - {name: c, kind: exec, command: &cmd two}
  - {name: d, kind: exec, command: *cmd}
`)

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []string{"a exec one", "b exec one", "c exec two", "d exec two"}, summary(cfg))
	})

	t.Run("each kind has its own fields: a field of another kind is not allowed", func(t *testing.T) {
		RunSetup(t)
		type fakeSpec struct {
			Base `yaml:",inline"`
			Path string `yaml:"path"`
		}
		kinds["fake"] = kind{
			newSpec: func() Spec { return &fakeSpec{} },
			prepare: func(Target) error { return nil },
		}
		t.Cleanup(func() { delete(kinds, "fake") })

		write(t, "targets:\n  - {name: f, kind: fake, path: x}\n")
		cfg, err := loadConfig(dir())
		require.NoError(t, err)
		assert.Equal(t, "x", cfg.Targets[0].Spec.(*fakeSpec).Path)

		write(t, "targets:\n  - {name: e, kind: exec, command: x, path: y}\n")
		_, err = loadConfig(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "line 2: field path not found")

		write(t, "targets:\n  - {name: f, kind: fake, command: x}\n")
		_, err = loadConfig(dir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "line 2: field command not found")
	})

	t.Run("problems are errors that say what is wrong", func(t *testing.T) {
		for name, tc := range map[string]struct{ content, want string }{
			"empty file":                        {"", "tijolo-build.yml is empty"},
			"invalid yaml":                      {"targets: [", "cannot read tijolo-build.yml"},
			"unknown top field":                 {"targets:\n  - {name: a, kind: exec, command: x}\ntarget: []\n", "line 3: field target not found"},
			"no targets":                        {"targets: []\n", "needs a targets list with at least one target"},
			"a scalar target":                   {"targets: [a]\n", "a target must be a mapping with a name, a kind and the fields of its kind, not a scalar"},
			"a list as a target":                {"targets:\n  - [x]\n", "not a list"},
			"a number as the kind":              {"targets:\n  - {name: a, kind: 1}\n", `target a has unknown kind "1"`},
			"a mapping of targets":              {"targets:\n  a: {kind: exec, command: x}\n", "a mapping where a list is expected"},
			"two documents":                     {"targets:\n  - {name: a, kind: exec, command: x}\n---\nx: y\n", "single YAML document"},
			"broken second document":            {"targets:\n  - {name: a, kind: exec, command: x}\n---\n[\n", "invalid YAML after the first document"},
			"unknown field":                     {"targets:\n  - {name: a, kind: exec, command: x}\n  - name: b\n    kind: exec\n    comand: y\n", "line 5: field comand not found"},
			"unknown field via merge":           {"targets:\n  - &base {name: a, kind: exec, comand: x}\n  - {<<: *base, name: b}\n", "field comand not found"},
			"an anchor that merges itself":      {"targets:\n  - &a {name: a, kind: exec, command: x, <<: *a}\n", "contains itself"},
			"no name":                           {"targets:\n  - {kind: exec, command: x}\n", "target 1 has no name"},
			"name with a slash":                 {"targets:\n  - {name: a/b, kind: exec, command: x}\n", `"a/b" is not a valid target name`},
			"name with a colon":                 {"targets:\n  - {name: 'a:b', kind: exec, command: x}\n", `"a:b" is not a valid target name`},
			"name with a space":                 {"targets:\n  - {name: 'a b', kind: exec, command: x}\n", `"a b" is not a valid target name`},
			"name with a dot":                   {"targets:\n  - {name: a.b, kind: exec, command: x}\n", `"a.b" is not a valid target name`},
			"name with non-ascii":               {"targets:\n  - {name: caf\u00e9, kind: exec, command: x}\n", "is not a valid target name"},
			"name starting with a -":            {"targets:\n  - {name: '-x', kind: exec, command: x}\n", `"-x" is not a valid target name`},
			"duplicate name":                    {"targets:\n  - {name: a, kind: exec, command: x}\n  - {name: a, kind: exec, command: y}\n", "target a is defined twice"},
			"no kind":                           {"targets:\n  - {name: a, command: x}\n", "target a has no kind (known kinds: exec, fetch, fileset)"},
			"unknown kind":                      {"targets:\n  - {name: a, kind: bogus}\n", `target a has unknown kind "bogus" (known kinds: exec, fetch, fileset)`},
			"input escaping the project":        {"targets:\n  - {name: a, kind: exec, command: x, inputs: ['../x']}\n", `inputs entry "../x" must be a relative path inside the project`},
			"absolute input":                    {"targets:\n  - {name: a, kind: exec, command: x, inputs: [/etc/passwd]}\n", `inputs entry "/etc/passwd" must be a relative path`},
			"the project directory itself":      {"targets:\n  - {name: a, kind: exec, command: x, inputs: ['.']}\n", `inputs entry "." must be a relative path`},
			"a backslash in an output":          {"targets:\n  - {name: a, kind: exec, command: x, outputs: ['a\\b']}\n", `outputs entry "a\\b" must be a relative path`},
			"a part of the outputs of a target": {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':b:files']}\n", `refers to a part of the outputs of a target, which is not supported yet; use :b for all of them`},
			"a reference with an empty target before a colon": {"targets:\n  - {name: a, kind: exec, command: x, inputs: ['::x']}\n", `segment 1 is empty`},
			"a fileset without include":                       {"targets:\n  - {name: a, kind: fileset}\n", "target a is of kind fileset and needs include"},
			"a fileset include that is a label":               {"targets:\n  - {name: a, kind: fileset, include: [':b']}\n", `include entry ":b" starts with a colon, which means a target in inputs; include entries are paths`},
			"a fileset include under tj-out":                  {"targets:\n  - {name: a, kind: fileset, include: [tj-out/b]}\n", `include entry "tj-out/b" is under tj-out, where the outputs of the targets are copied`},
			"a fileset include that is not a valid pattern":   {"targets:\n  - {name: a, kind: fileset, include: ['src/[a']}\n", `include entry "src/[a" is not a valid pattern`},
			"a fileset exclude that is a label":               {"targets:\n  - {name: a, kind: fileset, include: [x], exclude: [':b']}\n", `exclude entry ":b" starts with a colon, which means a target in inputs; exclude entries are paths`},
			"a fileset exclude that is not a valid pattern":   {"targets:\n  - {name: a, kind: fileset, include: [x], exclude: ['src/[a']}\n", `exclude entry "src/[a" is not a valid pattern`},
			"a fileset exclude listed twice":                  {"targets:\n  - {name: a, kind: fileset, include: [x], exclude: [y, y]}\n", `exclude lists "y" twice`},
			"a fileset include listed twice":                  {"targets:\n  - {name: a, kind: fileset, include: [x, x]}\n", `include lists "x" twice`},
			"an output that starts with a colon":              {"targets:\n  - {name: a, kind: exec, command: x, outputs: [':upper']}\n", `output ":upper" starts with a colon, which means a target in inputs`},
			"a reference without a name":                      {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':']}\n", `segment 1 is empty`},
			"a reference with a bad name":                     {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':bad name']}\n", `"bad name" is not a valid name`},
			"a reference that is not in canonical form":       {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':b:/x//y']}\n", `is not normalized: write /x/y`},
			"a reference names the input it came from":        {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':bad name']}\n", `in the inputs of target a (tijolo-build.yml)`},
			"an unsupported reference says where it is":       {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':b:files']}\n", `in the inputs of target a (tijolo-build.yml)`},
			"a reference listed twice":                        {"targets:\n  - {name: b, kind: exec, command: x, outputs: [o]}\n  - {name: a, kind: exec, command: x, inputs: [':b', ':b']}\n", `inputs lists ":b" twice`},
			"a reference to a target that does not exist":     {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':b']}\n", `input ":b" refers to a target that does not exist`},
			"a dependency cycle":                              {"targets:\n  - {name: a, kind: exec, command: x, inputs: [':b'], outputs: [o]}\n  - {name: b, kind: exec, command: x, inputs: [':a'], outputs: [p]}\n", `dependency cycle: a -> b -> a`},
			"an input under tj-out":                           {"targets:\n  - {name: a, kind: exec, command: x, inputs: [tj-out/copy/b]}\n", `is under tj-out, where the outputs of the targets are copied`},
			"an env entry with no name":                       {"targets:\n  - {name: a, kind: exec, command: x, env: ['=v']}\n", `env entry "=v" must be NAME or NAME=value`},
			"an env entry with a NUL byte":                    {"targets:\n  - {name: a, kind: exec, command: x, env: [\"A\\0\"]}\n", "has a NUL byte"},
			"an env name listed twice":                        {"targets:\n  - {name: a, kind: exec, command: x, env: [A, 'A=1']}\n", `env lists "A" twice`},
			"an input listed twice":                           {"targets:\n  - {name: a, kind: exec, command: x, inputs: [f, f]}\n", `inputs lists "f" twice`},
			"exec without command":                            {"targets:\n  - {name: a, kind: exec}\n", "target a is of kind exec and needs a command"},
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, tc.content)

				_, err := loadConfig(dir())

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("a tijolo-build.yml that cannot be read is an error", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, os.Mkdir(filepath.Join(dir(), "tijolo-build.yml"), 0o755)) // a directory with that name

		_, err := loadConfig(dir())

		require.Error(t, err)
		assert.Contains(t, err.Error(), "is a directory")
		assert.NotContains(t, err.Error(), "no tijolo-build.yml in")
	})

	t.Run("the message of a missing file falls back to the name given when the absolute path is unknown", func(t *testing.T) {
		RunSetup(t)
		absErrHook.WithError(errors.New("no current directory")).SetupInTest(t)

		_, err := loadConfig("relative-and-missing")

		require.Error(t, err)
		assert.Equal(t, "no tijolo-build.yml in relative-and-missing", err.Error())
	})

	t.Run("a missing file is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := loadConfig(dir())

		require.Error(t, err)
		assert.Contains(t, err.Error(), "no tijolo-build.yml in "+dir())
	})
}

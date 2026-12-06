package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/instacart/go-merrors/merrors"
	"go.yaml.in/yaml/v3"
)

// configFile is the name of the file that describes the project's targets.
const configFile = "tijolo-build.yml"

// Config is the content of a tijolo-build.yml.
type Config struct {
	// Targets are the targets in the order of the file.
	Targets []Target
}

// Target is one thing to build.
type Target struct {
	Name string
	// Kind says how the target is built. The only kind for now is "exec".
	Kind string
	// Command is the shell command of an "exec" target.
	Command string
}

// rawTarget is a target as written in the file.
type rawTarget struct {
	Name    string `yaml:"name"`
	Kind    string `yaml:"kind"`
	Command string `yaml:"command"`
}

// loadConfig reads dir/tijolo-build.yml.
func loadConfig(dir string) (Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if errors.Is(err, fs.ErrNotExist) {
		abs, absErr := filepath.Abs(dir) // say which directory, not "."
		if absErr != nil {
			abs = dir
		}
		return Config{}, merrors.Errorf("no %s in %s", configFile, abs)
	}
	if err != nil {
		return Config{}, merrors.Wrap(err)
	}
	var doc struct {
		Targets []rawTarget `yaml:"targets"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Config{}, merrors.Wrap(err, merrors.WithMessagef("cannot read %s", configFile))
	}
	if len(doc.Targets) == 0 {
		return Config{}, merrors.Errorf("%s needs a targets list with at least one target", configFile)
	}

	var cfg Config
	for i, raw := range doc.Targets {
		switch {
		case raw.Name == "":
			return Config{}, merrors.Errorf("%s: target %d has no name", configFile, i+1)
		case raw.Kind == "":
			return Config{}, merrors.Errorf("%s: target %s has no kind (known kinds: exec)", configFile, raw.Name)
		case raw.Kind != "exec":
			return Config{}, merrors.Errorf("%s: target %s has unknown kind %q (known kinds: exec)", configFile, raw.Name, raw.Kind)
		case strings.TrimSpace(raw.Command) == "":
			return Config{}, merrors.Errorf("%s: target %s is of kind exec and needs a command", configFile, raw.Name)
		}
		cfg.Targets = append(cfg.Targets, Target{Name: raw.Name, Kind: raw.Kind, Command: raw.Command})
	}
	return cfg, nil
}

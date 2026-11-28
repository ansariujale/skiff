// Package appconfig parses and validates an app's skiff.yaml (FR-2).
//
// Flow: Load reads the file → Parse decodes it strictly into a raw struct (raw.go)
// → toConfig converts and validates every field into a typed Config.
//
// A Config returned without an error is fully validated, so code outside this
// package never re-checks values (D-017).
package appconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config is a validated skiff.yaml with every default already applied.
type Config struct {
	Name      string // DNS label; becomes part of container and Nginx upstream names
	Port      int    // port the app listens on inside its container
	Instances int    // containers to run per release
	Health    Health
	Resources Resources
	Env       map[string]string // nil when skiff.yaml has no env block
}

// Health controls when a new container counts as ready to receive traffic.
type Health struct {
	Path         string
	Interval     time.Duration // time between checks
	Timeout      time.Duration // per-check timeout; never longer than Interval
	HealthyAfter int           // consecutive passing checks needed
}

// Resources holds per-container limits in the units the Docker API expects.
type Resources struct {
	NanoCPUs    int64 // 1 CPU = 1e9
	MemoryBytes int64
}

// FieldError describes one invalid field. Parse returns all of them joined with
// errors.Join, so the user can fix every problem in one pass.
type FieldError struct {
	Field   string // dotted path, e.g. "health.timeout" or "env.API_KEY"
	Problem string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Problem }

// Parse decodes and validates skiff.yaml content.
// Unknown keys are rejected so that a typo (e.g. "helth:") fails instead of silently
// falling back to a default (D-016).
func Parse(data []byte) (Config, error) {
	var raw rawConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	// WHY: an empty file returns io.EOF. Treat it as an empty document, so the user
	// gets the useful "name is required, port is required" instead of "EOF".
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("decode skiff.yaml: %w", err)
	}
	return raw.toConfig()
}

// Load reads and parses the skiff.yaml at path. A missing file returns an error
// wrapping fs.ErrNotExist, so callers can tell "no config" apart from "bad config".
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read app config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

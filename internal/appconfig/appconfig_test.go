// Tests for skiff.yaml parsing (F-001 tests 1–3).
//
// They live in package appconfig_test (black-box): they use only the exported API,
// exactly as the agent will, so a refactor of the internals can't break them.
package appconfig_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ansariujale/skiff/internal/appconfig"
)

const mib = 1024 * 1024

// F-001 test 1: a complete, valid file maps every field to the typed Config.
func TestParse_ValidFile(t *testing.T) {
	input := `
name: my-api
port: 8080
instances: 2
health:
  path: /healthz
  interval: 5s
  timeout: 2s
  healthy_after: 4
resources:
  cpu: "1.5"
  memory: 512m
env:
  NODE_ENV: production
  LOG_LEVEL: debug
`
	got, err := appconfig.Parse([]byte(input))
	if err != nil {
		t.Fatalf("Parse returned an error for a valid file: %v", err)
	}

	want := appconfig.Config{
		Name:      "my-api",
		Port:      8080,
		Instances: 2,
		Health: appconfig.Health{
			Path:         "/healthz",
			Interval:     5 * time.Second,
			Timeout:      2 * time.Second,
			HealthyAfter: 4,
		},
		Resources: appconfig.Resources{
			NanoCPUs:    1_500_000_000, // Docker expresses CPU limits in billionths of a CPU
			MemoryBytes: 512 * mib,
		},
		Env: map[string]string{"NODE_ENV": "production", "LOG_LEVEL": "debug"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

// F-001 test 3: only the required fields are given, so every default from D-017 applies.
func TestParse_AppliesDefaults(t *testing.T) {
	got, err := appconfig.Parse([]byte("name: web\nport: 3000\n"))
	if err != nil {
		t.Fatalf("Parse returned an error for a minimal file: %v", err)
	}

	want := appconfig.Config{
		Name:      "web",
		Port:      3000,
		Instances: 1,
		Health: appconfig.Health{
			Path:         "/health",
			Interval:     2 * time.Second,
			Timeout:      1 * time.Second,
			HealthyAfter: 3,
		},
		Resources: appconfig.Resources{
			NanoCPUs:    500_000_000,
			MemoryBytes: 256 * mib,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("defaults mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

// Memory accepts Docker-style binary units, case-insensitively.
func TestParse_MemoryUnits(t *testing.T) {
	cases := map[string]int64{
		"6m":       6 * mib,
		"6144k":    6 * mib,
		"1g":       1024 * mib,
		"2G":       2048 * mib,
		"8388608":  8 * mib, // plain number = bytes
		"8388608b": 8 * mib,
	}
	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			cfg, err := appconfig.Parse([]byte("name: a\nport: 1\nresources:\n  memory: " + in + "\n"))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.Resources.MemoryBytes != want {
				t.Errorf("memory %q = %d bytes, want %d", in, cfg.Resources.MemoryBytes, want)
			}
		})
	}
}

// CPU may be written quoted ("0.5") or as a bare YAML number (0.5, 2).
func TestParse_CPUQuotedOrBare(t *testing.T) {
	cases := map[string]int64{
		`"0.25"`: 250_000_000,
		`0.25`:   250_000_000,
		`2`:      2_000_000_000,
	}
	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			cfg, err := appconfig.Parse([]byte("name: a\nport: 1\nresources:\n  cpu: " + in + "\n"))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.Resources.NanoCPUs != want {
				t.Errorf("cpu %s = %d NanoCPUs, want %d", in, cfg.Resources.NanoCPUs, want)
			}
		})
	}
}

// F-001 test 2: each invalid value is reported as a FieldError naming the field.
func TestParse_ValidationErrors(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		wantFields []string
	}{
		{"missing name", "port: 8080", []string{"name"}},
		{"name not a DNS label", "name: My_App\nport: 1", []string{"name"}},
		{"name too long", "name: " + strings.Repeat("a", 64) + "\nport: 1", []string{"name"}},
		{"missing port", "name: a", []string{"port"}},
		{"port zero", "name: a\nport: 0", []string{"port"}},
		{"port above 65535", "name: a\nport: 70000", []string{"port"}},
		{"instances zero", "name: a\nport: 1\ninstances: 0", []string{"instances"}},
		{"instances negative", "name: a\nport: 1\ninstances: -1", []string{"instances"}},
		{"health path without slash", "name: a\nport: 1\nhealth:\n  path: health", []string{"health.path"}},
		{"interval not a duration", "name: a\nport: 1\nhealth:\n  interval: soon", []string{"health.interval"}},
		{"interval zero", "name: a\nport: 1\nhealth:\n  interval: 0s", []string{"health.interval"}},
		{"timeout longer than interval", "name: a\nport: 1\nhealth:\n  interval: 1s\n  timeout: 2s", []string{"health.timeout"}},
		{"healthy_after zero", "name: a\nport: 1\nhealth:\n  healthy_after: 0", []string{"health.healthy_after"}},
		{"cpu not a number", "name: a\nport: 1\nresources:\n  cpu: lots", []string{"resources.cpu"}},
		{"cpu zero", "name: a\nport: 1\nresources:\n  cpu: \"0\"", []string{"resources.cpu"}},
		{"memory unknown unit", "name: a\nport: 1\nresources:\n  memory: 256x", []string{"resources.memory"}},
		{"memory below Docker minimum", "name: a\nport: 1\nresources:\n  memory: 1m", []string{"resources.memory"}},
		{"env key not a valid name", "name: a\nport: 1\nenv:\n  1BAD: x", []string{"env.1BAD"}},
		{"empty file", "", []string{"name", "port"}},
		{"several problems reported together", "name: Bad Name\nport: 0\ninstances: 0", []string{"name", "port", "instances"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := appconfig.Parse([]byte(tc.input))
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			got := fieldsOf(err)
			slices.Sort(got)
			want := slices.Clone(tc.wantFields)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("fields with errors = %v, want %v (error: %v)", got, want, err)
			}
		})
	}
}

// A typo in a key must fail loudly rather than silently fall back to a default (D-016).
func TestParse_RejectsUnknownKeys(t *testing.T) {
	_, err := appconfig.Parse([]byte("name: a\nport: 1\nhelth:\n  path: /x\n"))
	if err == nil || !strings.Contains(err.Error(), "helth") {
		t.Fatalf("expected an error mentioning the unknown key %q, got: %v", "helth", err)
	}
}

func TestParse_RejectsMalformedYAML(t *testing.T) {
	if _, err := appconfig.Parse([]byte("name: [unclosed\n")); err == nil {
		t.Fatal("expected an error for malformed YAML, got nil")
	}
}

func TestLoad_ReadsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skiff.yaml")
	if err := os.WriteFile(path, []byte("name: from-file\nport: 9000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := appconfig.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Name != "from-file" || cfg.Port != 9000 {
		t.Errorf("Load returned %+v", cfg)
	}
}

// The message a user sees names the file, the field and the problem.
func TestLoad_InvalidFileErrorNamesPathAndField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skiff.yaml")
	if err := os.WriteFile(path, []byte("name: ok\nport: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := appconfig.Load(path)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	msg := err.Error()
	for _, want := range []string{path, "port:", "outside 1–65535"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
	if got := fieldsOf(err); !slices.Equal(got, []string{"port"}) {
		t.Errorf("FieldErrors lost through wrapping: got %v", got)
	}
}

func TestParse_RejectsOverflowingMemory(t *testing.T) {
	_, err := appconfig.Parse([]byte("name: a\nport: 1\nresources:\n  memory: 9999999999999g\n"))
	if got := fieldsOf(err); !slices.Equal(got, []string{"resources.memory"}) {
		t.Fatalf("fields with errors = %v, want [resources.memory] (error: %v)", got, err)
	}
}

// Callers must be able to tell "no skiff.yaml in the repo" apart from "invalid skiff.yaml".
func TestLoad_MissingFileIsNotExist(t *testing.T) {
	_, err := appconfig.Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected an error wrapping fs.ErrNotExist, got: %v", err)
	}
}

// fieldsOf walks an error tree (errors.Join and %w wrapping) and returns the Field of
// every *appconfig.FieldError inside it.
func fieldsOf(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		var multi interface{ Unwrap() []error }
		if errors.As(e, &multi) {
			for _, child := range multi.Unwrap() {
				walk(child)
			}
			return
		}
		var fe *appconfig.FieldError
		if errors.As(e, &fe) {
			out = append(out, fe.Field)
		}
	}
	walk(err)
	return out
}

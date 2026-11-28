package appconfig

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Defaults from D-017.
// WHY default resource limits: NFR-6 requires a limit on every container, so a missing
// resources block must never mean "unlimited".
const (
	defaultInstances    = 1
	defaultHealthPath   = "/health"
	defaultInterval     = "2s"
	defaultTimeout      = "1s"
	defaultHealthyAfter = 3
	defaultCPU          = "0.5"
	defaultMemory       = "256m"
)

var (
	// DNS label (RFC 1123): lowercase letters, digits and '-', 1–63 chars, no '-' at either end.
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// POSIX environment variable name.
	envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// rawConfig mirrors skiff.yaml as written by a person.
// Pointers tell "missing" (nil → apply the default) apart from "set to zero" (→ validate).
// Durations, CPU and memory stay strings until toConfig converts them.
type rawConfig struct {
	Name      string            `yaml:"name"`
	Port      *int              `yaml:"port"`
	Instances *int              `yaml:"instances"`
	Health    rawHealth         `yaml:"health"`
	Resources rawResources      `yaml:"resources"`
	Env       map[string]string `yaml:"env"`
}

type rawHealth struct {
	Path         *string `yaml:"path"`
	Interval     *string `yaml:"interval"`
	Timeout      *string `yaml:"timeout"`
	HealthyAfter *int    `yaml:"healthy_after"`
}

type rawResources struct {
	CPU    *string `yaml:"cpu"`
	Memory *string `yaml:"memory"`
}

// toConfig applies defaults and validates every field, collecting all problems
// instead of stopping at the first one.
func (r rawConfig) toConfig() (Config, error) {
	var errs []error
	fail := func(field, format string, args ...any) {
		errs = append(errs, &FieldError{Field: field, Problem: fmt.Sprintf(format, args...)})
	}

	cfg := Config{Name: r.Name}

	switch {
	case r.Name == "":
		fail("name", "is required")
	case !dnsLabel.MatchString(r.Name):
		fail("name", "%q must be 1–63 lowercase letters, digits or '-', not starting or ending with '-'", r.Name)
	}

	switch {
	case r.Port == nil:
		fail("port", "is required")
	case *r.Port < 1 || *r.Port > 65535:
		fail("port", "%d is outside 1–65535", *r.Port)
	default:
		cfg.Port = *r.Port
	}

	cfg.Instances = valueOr(r.Instances, defaultInstances)
	if cfg.Instances < 1 {
		fail("instances", "must be at least 1, got %d", cfg.Instances)
	}

	cfg.Health.Path = valueOr(r.Health.Path, defaultHealthPath)
	if len(cfg.Health.Path) == 0 || cfg.Health.Path[0] != '/' {
		fail("health.path", "%q must start with '/'", cfg.Health.Path)
	}

	interval, intervalErr := parsePositiveDuration(valueOr(r.Health.Interval, defaultInterval))
	if intervalErr != nil {
		fail("health.interval", "%v", intervalErr)
	}
	timeout, timeoutErr := parsePositiveDuration(valueOr(r.Health.Timeout, defaultTimeout))
	if timeoutErr != nil {
		fail("health.timeout", "%v", timeoutErr)
	}
	// Compare only when both parsed, so one bad value isn't reported twice.
	if intervalErr == nil && timeoutErr == nil && timeout > interval {
		fail("health.timeout", "%s must not be longer than health.interval (%s)", timeout, interval)
	}
	cfg.Health.Interval, cfg.Health.Timeout = interval, timeout

	cfg.Health.HealthyAfter = valueOr(r.Health.HealthyAfter, defaultHealthyAfter)
	if cfg.Health.HealthyAfter < 1 {
		fail("health.healthy_after", "must be at least 1, got %d", cfg.Health.HealthyAfter)
	}

	nanoCPUs, err := parseCPU(valueOr(r.Resources.CPU, defaultCPU))
	if err != nil {
		fail("resources.cpu", "%v", err)
	}
	cfg.Resources.NanoCPUs = nanoCPUs

	memory, err := parseMemory(valueOr(r.Resources.Memory, defaultMemory))
	if err != nil {
		fail("resources.memory", "%v", err)
	}
	cfg.Resources.MemoryBytes = memory

	// Sorted so errors come out in the same order every run (maps are unordered).
	keys := make([]string, 0, len(r.Env))
	for k := range r.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !envKey.MatchString(k) {
			fail("env."+k, "is not a valid variable name (letters, digits, '_'; must not start with a digit)")
		}
	}
	if len(r.Env) > 0 {
		cfg.Env = r.Env
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// valueOr returns *p, or def when the field was missing from the file.
func valueOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

func parsePositiveDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration (examples: 500ms, 2s, 1m)", s)
	}
	if d <= 0 {
		return 0, fmt.Errorf("must be greater than 0, got %s", s)
	}
	return d, nil
}

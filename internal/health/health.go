// Package health decides when a newly started container is ready for traffic:
// its health endpoint must pass N checks in a row before the caller's deadline
// (FR-10, FR-11). Rules R1–R8 are listed in docs/lld/health.md.
//
// Called by the agent after starting "green" containers, before switching Nginx.
package health

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ansariujale/skiff/internal/appconfig"
)

// Doer is the one method this package needs from an HTTP client.
// *http.Client satisfies it; tests pass a fake, so no real network is used.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// ErrUnhealthy is returned (wrapped) when the deadline passes before the app is healthy.
var ErrUnhealthy = errors.New("health: not healthy")

// Checker runs health checks with one HTTP client.
type Checker struct {
	client Doer
}

// New returns a Checker that sends requests through client.
func New(client Doer) *Checker {
	return &Checker{client: client}
}

// WaitHealthy checks baseURL+h.Path until h.HealthyAfter consecutive checks pass (R1).
// The first check runs immediately; after each check it waits h.Interval.
//
// The overall deadline is the caller's: it returns an error wrapping ErrUnhealthy and
// ctx.Err() as soon as ctx ends (R6). A failed check is never fatal by itself, because a
// starting app may refuse connections or return 503 for a while (R4).
func (c *Checker) WaitHealthy(ctx context.Context, baseURL string, h appconfig.Health) error {
	url := strings.TrimRight(baseURL, "/") + h.Path
	// WHY build the request once, up front: a malformed URL can never become healthy,
	// so it must fail now instead of being retried until the deadline.
	base, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("health: invalid URL: %w", err)
	}
	passes := 0
	var lastErr error

	for {
		// WHY check ctx first: an already-cancelled caller must not trigger a request.
		if err := ctx.Err(); err != nil {
			return unhealthy(err, passes, h.HealthyAfter, lastErr)
		}

		if err := c.checkOnce(ctx, base, h.Timeout); err != nil {
			passes = 0 // R2: the streak must be consecutive
			lastErr = err
		} else {
			passes++
			if passes == h.HealthyAfter {
				return nil
			}
		}

		// WHY a Timer and not time.After: Stop releases it immediately when ctx ends.
		wait := time.NewTimer(h.Interval)
		select {
		case <-ctx.Done():
			wait.Stop()
			return unhealthy(ctx.Err(), passes, h.HealthyAfter, lastErr)
		case <-wait.C:
		}
	}
}

// checkOnce makes one GET with its own timeout (R5). nil means the check passed (R3).
func (c *Checker) checkOnce(ctx context.Context, base *http.Request, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Clone gives each check its own context (and so its own timeout) on the same URL.
	resp, err := c.client.Do(base.Clone(ctx))
	if err != nil {
		return fmt.Errorf("GET %s: %w", base.URL, err)
	}
	// INVARIANT: the body is drained and closed on every path, or keep-alive connections
	// leak and the agent eventually runs out of sockets (R7).
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("GET %s: status %d", base.URL, resp.StatusCode)
	}
	return nil
}

func unhealthy(cause error, passes, want int, lastErr error) error {
	if lastErr == nil {
		return fmt.Errorf("%w (%d/%d checks passed): %w", ErrUnhealthy, passes, want, cause)
	}
	return fmt.Errorf("%w (%d/%d checks passed, last failure: %v): %w", ErrUnhealthy, passes, want, lastErr, cause)
}

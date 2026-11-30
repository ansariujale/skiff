// Tests for the health checker (F-001 test 4). See docs/lld/health.md for rules R1–R8.
//
// Every test runs inside synctest.Test (D-020): the bubble has a fake clock that jumps
// forward whenever all goroutines are blocked, so a "60 second" test takes microseconds
// and elapsed times can be asserted exactly. The HTTP client is a fake Doer, because a
// bubble must not wait on real network I/O.
package health_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ansariujale/skiff/internal/appconfig"
	"github.com/ansariujale/skiff/internal/health"
)

// settings used by most tests: check every 2s, 1s per check, healthy after 3 passes.
var settings = appconfig.Health{
	Path:         "/health",
	Interval:     2 * time.Second,
	Timeout:      1 * time.Second,
	HealthyAfter: 3,
}

// fakeDoer answers each request with the next scripted result and records what it saw.
// After the script runs out it repeats the last result.
type fakeDoer struct {
	mu       sync.Mutex
	script   []result
	requests []*http.Request
	bodies   []*trackedBody
}

type result struct {
	status int
	err    error
	hang   bool // block until the request's context is cancelled (a hung app)
}

func (f *fakeDoer) Do(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	r := f.script[min(len(f.requests)-1, len(f.script)-1)]
	f.mu.Unlock()

	if r.hang {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	if r.err != nil {
		return nil, r.err
	}
	body := &trackedBody{Reader: strings.NewReader("ok")}
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	f.mu.Unlock()
	return &http.Response{StatusCode: r.status, Body: body}, nil
}

func (f *fakeDoer) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

func statuses(codes ...int) []result {
	out := make([]result, len(codes))
	for i, c := range codes {
		out[i] = result{status: c}
	}
	return out
}

// R1, R8: three passing checks in a row → healthy; first check immediately, then one per interval.
func TestWaitHealthy_PassesAfterNConsecutive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := &fakeDoer{script: statuses(200)}
		start := time.Now()

		err := health.New(doer).WaitHealthy(context.Background(), "http://10.0.0.5:8080/", settings)
		if err != nil {
			t.Fatalf("WaitHealthy: %v", err)
		}
		if got := doer.calls(); got != 3 {
			t.Errorf("checks made = %d, want 3", got)
		}
		if elapsed := time.Since(start); elapsed != 4*time.Second {
			t.Errorf("elapsed = %s, want 4s (checks at 0s, 2s, 4s)", elapsed)
		}
		if doer.calls() == 0 {
			t.Fatal("no request was made")
		}
		req := doer.requests[0]
		if req.Method != http.MethodGet || req.URL.String() != "http://10.0.0.5:8080/health" {
			t.Errorf("request = %s %s, want GET http://10.0.0.5:8080/health", req.Method, req.URL)
		}
	})
}

// R2: pass, fail, then three passes → healthy only after the streak restarts.
func TestWaitHealthy_FailureResetsStreak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := &fakeDoer{script: statuses(200, 200, 503, 200, 200, 200)}

		if err := health.New(doer).WaitHealthy(context.Background(), "http://app", settings); err != nil {
			t.Fatalf("WaitHealthy: %v", err)
		}
		if got := doer.calls(); got != 6 {
			t.Errorf("checks made = %d, want 6 (the 503 resets the streak)", got)
		}
	})
}

// R3: only 2xx passes.
func TestWaitHealthy_NonSuccessStatusFails(t *testing.T) {
	for _, code := range []int{301, 404, 500, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				err := health.New(&fakeDoer{script: statuses(code)}).WaitHealthy(ctx, "http://app", settings)
				if !errors.Is(err, health.ErrUnhealthy) {
					t.Fatalf("status %d: err = %v, want ErrUnhealthy", code, err)
				}
			})
		})
	}
}

// R4: "connection refused" while the app boots is a failed check, not a fatal error.
func TestWaitHealthy_TransportErrorIsRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		refused := result{err: errors.New("dial tcp: connection refused")}
		doer := &fakeDoer{script: append([]result{refused, refused}, statuses(200)...)}

		if err := health.New(doer).WaitHealthy(context.Background(), "http://app", settings); err != nil {
			t.Fatalf("WaitHealthy: %v", err)
		}
		if got := doer.calls(); got != 5 {
			t.Errorf("checks made = %d, want 5 (2 refused + 3 passes)", got)
		}
	})
}

// R5: a check that hangs is cut off after h.Timeout and counts as a failure.
func TestWaitHealthy_HungCheckTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := &fakeDoer{script: append([]result{{hang: true}}, statuses(200)...)}
		start := time.Now()

		if err := health.New(doer).WaitHealthy(context.Background(), "http://app", settings); err != nil {
			t.Fatalf("WaitHealthy: %v", err)
		}
		// hung check ends at 1s (timeout), then 2s gap, passes at 3s, 5s, 7s.
		if elapsed := time.Since(start); elapsed != 7*time.Second {
			t.Errorf("elapsed = %s, want 7s", elapsed)
		}
	})
}

// R6: never healthy → returns when ctx ends, with an error that says why.
func TestWaitHealthy_GivesUpWhenContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		start := time.Now()

		err := health.New(&fakeDoer{script: statuses(503)}).WaitHealthy(ctx, "http://app", settings)

		if !errors.Is(err, health.ErrUnhealthy) {
			t.Errorf("err = %v, want it to wrap ErrUnhealthy", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want it to wrap context.DeadlineExceeded", err)
		}
		if err != nil && !strings.Contains(err.Error(), "503") {
			t.Errorf("err = %q, want it to mention the last failure (503)", err)
		}
		if elapsed := time.Since(start); elapsed != 60*time.Second {
			t.Errorf("elapsed = %s, want exactly 60s (return promptly at the deadline)", elapsed)
		}
	})
}

// R6: an already-cancelled context returns at once without hammering the app.
func TestWaitHealthy_CancelledContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := health.New(&fakeDoer{script: statuses(200)}).WaitHealthy(ctx, "http://app", settings)
		if !errors.Is(err, health.ErrUnhealthy) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want ErrUnhealthy and context.Canceled", err)
		}
	})
}

// A malformed URL can never become healthy, so it must fail at once instead of
// retrying until the deadline, and must not look like ErrUnhealthy.
func TestWaitHealthy_InvalidURLFailsFast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		doer := &fakeDoer{script: statuses(200)}
		start := time.Now()

		err := health.New(doer).WaitHealthy(ctx, "http://bad host\x7f", settings)

		if err == nil || errors.Is(err, health.ErrUnhealthy) {
			t.Fatalf("err = %v, want a URL error that is not ErrUnhealthy", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("elapsed = %s, want 0 (fail fast)", elapsed)
		}
		if doer.calls() != 0 {
			t.Errorf("requests made = %d, want 0", doer.calls())
		}
	})
}

// The real *http.Client satisfies Doer and works end to end against a local server.
// Runs in real time (outside a bubble, because it uses a real socket), with tiny intervals.
func TestWaitHealthy_RealHTTPServer(t *testing.T) {
	var hits int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if r.URL.Path != "/ready" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if n == 1 { // the app is still starting on the first check
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	h := appconfig.Health{Path: "/ready", Interval: 10 * time.Millisecond, Timeout: time.Second, HealthyAfter: 2}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := health.New(srv.Client()).WaitHealthy(ctx, srv.URL, h); err != nil {
		t.Fatalf("WaitHealthy: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 3 {
		t.Errorf("server hits = %d, want 3 (one 503, then two passes)", hits)
	}
}

// R7: every body is closed, passing or failing, or connections leak.
func TestWaitHealthy_ClosesEveryBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doer := &fakeDoer{script: statuses(500, 200, 200, 200)}

		if err := health.New(doer).WaitHealthy(context.Background(), "http://app", settings); err != nil {
			t.Fatalf("WaitHealthy: %v", err)
		}
		// Guard: without this, the test would pass vacuously when no request is made.
		if len(doer.bodies) != 4 {
			t.Fatalf("responses received = %d, want 4", len(doer.bodies))
		}
		for i, b := range doer.bodies {
			if !b.closed {
				t.Errorf("response body %d was not closed", i)
			}
		}
	})
}

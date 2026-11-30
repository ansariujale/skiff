# LLD — `internal/health`

## 1. Purpose
Decide when a newly started container is ready for traffic: it must answer its health endpoint successfully **N times in a row** before the caller's deadline (FR-10, FR-11).

## 2. Public API

```go
// Doer is the one method health needs from an HTTP client. *http.Client satisfies it.
type Doer interface {
    Do(*http.Request) (*http.Response, error)
}

func New(client Doer) *Checker

// WaitHealthy checks baseURL + h.Path until h.HealthyAfter consecutive checks pass.
// It returns nil when healthy, or an error wrapping ErrUnhealthy when ctx ends first.
func (c *Checker) WaitHealthy(ctx context.Context, baseURL string, h appconfig.Health) error

var ErrUnhealthy = errors.New("health: not healthy")
```

The **overall deadline comes from the caller's `ctx`** (the agent sets it, e.g. 60 s). The package itself only knows the per-check settings in `appconfig.Health`.

## 3. Files

| File | Contents |
|---|---|
| `health.go` | `Doer`, `Checker`, `New`, `WaitHealthy`, `ErrUnhealthy` |
| `health_test.go` | Black-box tests, run inside `testing/synctest` bubbles (D-020) |

## 4. Internal flow

```
WaitHealthy(ctx, baseURL, h)
  url = baseURL without trailing "/" + h.Path
  base = http.NewRequest(GET, url)                     built once; bad URL → return error now
  passes = 0
  loop:
    err = checkOnce(ctx, base, h.Timeout)
        ctx2 = context.WithTimeout(ctx, h.Timeout)        per-check timeout
        client.Do(base.Clone(ctx2))                        same URL, fresh context
        drain + close body                                 (always, even on failure)
        pass ⇔ no error and 200 ≤ status ≤ 299
    pass → passes++ ; if passes == h.HealthyAfter → return nil
    fail → passes = 0 ; remember err as lastErr
    wait h.Interval, or stop if ctx is done → return ErrUnhealthy + ctx.Err() + lastErr
```

- The first check runs immediately; the interval is the gap **after** each check.
- Healthy in the best case after `(HealthyAfter - 1) × Interval` plus the checks' own time.
- Redirects (3xx) count as failures. The health endpoint should answer directly.

## 5. Rules

| # | Rule |
|---|---|
| R1 | Healthy after exactly `HealthyAfter` consecutive passing checks |
| R2 | Any failure resets the streak to 0 |
| R3 | Pass = 2xx status; anything else (3xx, 4xx, 5xx) fails |
| R4 | A transport error (connection refused, reset) is a failure, not a fatal error, because the app may still be starting |
| R5 | Each check is cut off after `h.Timeout`; a hung app counts as a failed check |
| R6 | When `ctx` ends, return promptly with an error wrapping `ErrUnhealthy` and `ctx.Err()`, mentioning the last failure |
| R7 | Every response body is closed, so connections don't leak (`bodyclose`) |
| R8 | Requests are `GET` to `baseURL + h.Path` |

## 6. Errors

| Situation | Error | Detect with |
|---|---|---|
| Never became healthy before ctx ended | wraps `ErrUnhealthy` and `ctx.Err()` | `errors.Is(err, health.ErrUnhealthy)`; `errors.Is(err, context.DeadlineExceeded)` |
| Invalid URL | `health: invalid URL: …`, returned before any request or wait | non-nil and **not** `ErrUnhealthy` |

## 7. Tests (F-001 test 4)

| Test | Rule |
|---|---|
| `TestWaitHealthy_PassesAfterNConsecutive` | R1, R8; checks fake elapsed time |
| `TestWaitHealthy_FailureResetsStreak` | R2 |
| `TestWaitHealthy_NonSuccessStatusFails` | R3 |
| `TestWaitHealthy_TransportErrorIsRetried` | R4 |
| `TestWaitHealthy_HungCheckTimesOut` | R5 |
| `TestWaitHealthy_GivesUpWhenContextEnds` | R6 |
| `TestWaitHealthy_ClosesEveryBody` | R7 |
| `TestWaitHealthy_CancelledContext` | R6 (already cancelled) |
| `TestWaitHealthy_InvalidURLFailsFast` | invalid URL error |
| `TestWaitHealthy_RealHTTPServer` | the real `*http.Client` plugs in (real time, real socket) |

Coverage: 100%.

## 8. Extending it
- Other check types (TCP connect, exec in the container): add a small `probe` interface with one method, and keep the streak logic in `WaitHealthy`.
- Continuous health monitoring after a deploy reuses `checkOnce`.

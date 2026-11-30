# Skiff — Code Design (HLD)

[ARCHITECTURE.md](ARCHITECTURE.md) describes the **system**: services, databases and how a deploy flows between them. This document describes the **code**: which programs exist, how each is split into packages, what each package is responsible for, the interfaces between them, and the contracts between services.

Low-level design (the internals of one package) lives in [`lld/`](lld/). Each package's LLD is written when that package is built.

Status legend: ✅ built · 🔜 next · ⏳ planned

---

## 1. Programs

Skiff is five programs in one repository:

| Program | Language | Source | Runs where | Talks to |
|---|---|---|---|---|
| **controlplane** | Go | `cmd/controlplane` | central server | PostgreSQL, Redis, GitHub webhooks |
| **builder** | Go | `cmd/builder` | central server (N copies) | Redis queue, registry, controlplane, logs |
| **agent** | Go | `cmd/agent` | every app server | controlplane, Docker, Nginx, registry, logs |
| **api** | Node.js (TypeScript) | `api/` | central server | controlplane REST, MongoDB, Redis pub/sub |
| **web** | Next.js (TypeScript) | `web/` | central server | api (GraphQL) |

The three Go programs share one Go module (`github.com/ansariujale/skiff`), so they share packages under `internal/` without versioning them separately (D-018).

## 2. Repository layout

```
skiff/
├── cmd/                     one folder per Go program; wiring only, no logic
│   ├── agent/
│   ├── builder/
│   └── controlplane/
├── internal/                all Go logic (importable only inside this module)
├── api/                     Node.js GraphQL service
├── web/                     Next.js dashboard
├── migrations/              PostgreSQL schema (SQL files, applied in order)
├── deploy/                  docker-compose.yml, install-agent.sh, nginx templates
├── loadtest/                k6 scripts + failure scripts (proof tests)
└── docs/                    REQUIREMENTS, ARCHITECTURE, DESIGN, lld/
```

## 3. The dependency rule

Each Go package falls into one of four kinds. Imports only point in the direction of the arrows.

```mermaid
flowchart LR
    CMD["cmd/*<br/>wiring"] --> SVC["Services<br/>agent, controlplane, build"]
    CMD --> ADP["Adapters<br/>docker, nginx, postgres,<br/>redis, mongo, http client"]
    SVC --> CORE["Core (pure)<br/>appconfig, model, reconcile,<br/>webhook, secrets"]
    SVC --> PORT["Ports (interfaces)<br/>container.Runtime, proxy.Router,<br/>store.Store, queue.BuildQueue, ..."]
    ADP -. implements .-> PORT
    ADP --> CORE
```

| Kind | What it contains | Rule | Tested by |
|---|---|---|---|
| **Core** | Pure logic: input in, output out | No I/O, no network, no clock, no imports of adapters | Unit tests with plain values |
| **Ports** | Small Go interfaces describing what a service needs from the outside world | Defined next to the code that *uses* them; only the methods actually called | — |
| **Services** | Orchestration: call core logic, use ports to act | Depend on ports, never on a concrete adapter | Unit tests with fakes |
| **Adapters** | Real implementations: Docker SDK, Nginx files, SQL, Redis | Thin: translate between the port and the external system | Integration tests (real Docker/Postgres/Redis) |

**Why this matters:** the hard logic (what to start, what to stop, is this deploy stale) is tested in milliseconds with no infrastructure, because it never touches the infrastructure. Only the thin adapters need slow integration tests.

## 4. Go package catalogue

### Shared core
| Package | Responsibility | Used by | Status |
|---|---|---|---|
| `internal/appconfig` | Parse and validate `skiff.yaml` into a typed `Config` | builder, agent | ✅ |
| `internal/model` | Domain types: App, Build, Release, Deploy, Node, Generation; the deploy state machine (which status transitions are legal) | all Go programs | ⏳ M2 |
| `internal/platform/logging` | One `log/slog` JSON logger setup for every program | all | ⏳ |
| `internal/platform/metrics` | Prometheus registry and HTTP handler (NFR-7) | all | ⏳ |
| `internal/platform/envconfig` | Read each program's own settings (addresses, tokens) from environment variables | all `cmd/*` | ⏳ |

### Agent (runs on each server)
| Package | Kind | Responsibility | Status |
|---|---|---|---|
| `internal/health` | service | Poll an HTTP endpoint until it passes N checks in a row, or give up when the caller's context ends | 🔜 F-001 step 3 |
| `internal/container` | port | `Runtime` interface: pull, start, stop, list, watch events | ⏳ F-001 step 4 |
| `internal/container/docker` | adapter | `Runtime` using the Docker Engine SDK | ⏳ F-001 step 4–5 |
| `internal/proxy` | port | `Router` interface: point an app's traffic at a set of backends | ⏳ F-002 |
| `internal/proxy/nginx` | adapter | Write the upstream file, test the config, `nginx -s reload` | ⏳ F-002 |
| `internal/reconcile` | core | **Pure** function: given desired state and running containers, return the list of actions (start, wait healthy, switch, drain, stop) | ⏳ M3 |
| `internal/agent` | service | The loop: fetch desired state → `reconcile.Plan` → execute actions through ports → report status | ⏳ F-001 step 6 / M3 |
| `internal/cpclient` | adapter | HTTP client the agent and builder use to call the controlplane | ⏳ M2 |

### Control plane
| Package | Kind | Responsibility | Status |
|---|---|---|---|
| `internal/webhook` | core | Verify GitHub's HMAC signature (constant-time) and extract repo, branch and commit from the payload | ⏳ M2 |
| `internal/secrets` | core | AES-256-GCM encrypt and decrypt for env secrets | ⏳ M2 |
| `internal/store` | port | Repository interfaces (Apps, Builds, Releases, Deploys, Nodes) plus `InTx` for transactions | ⏳ M2 |
| `internal/store/postgres` | adapter | `store` using pgx; runs `migrations/` | ⏳ M2 |
| `internal/queue` | port | `BuildQueue`: enqueue, claim with a lease, renew, finish | ⏳ M2 |
| `internal/queue/redisqueue` | adapter | `BuildQueue` on Redis streams + `SET NX` leases | ⏳ M2 |
| `internal/controlplane` | service | Use cases: register a push, record a build result, create a release (generation + 1), roll back, register a node, accept heartbeats | ⏳ M2 |
| `internal/controlplane/httpapi` | adapter | REST handlers + auth middleware; turns HTTP into service calls | ⏳ M2 |

### Builder
| Package | Kind | Responsibility | Status |
|---|---|---|---|
| `internal/build` | service | The pipeline: claim → clone at commit → read `skiff.yaml` → build image → push → report | ⏳ M2 |
| `internal/build/gitsrc` | adapter | Shallow clone at an exact commit | ⏳ M2 |
| `internal/logsink` | port | `Sink`: write log lines for a build or a container | ⏳ M2 |
| `internal/logsink/mongosink`, `redissink`, `fanout` | adapters | Store lines in MongoDB, publish them live on Redis, or both at once | ⏳ M2 / M4 |

`logsink` is shared by the builder (build logs) and the agent (runtime logs), so log handling is written once (DRY).

## 5. Key interfaces (draft)

These are the boundaries between packages. Each signature is a draft: it's confirmed, or changed through a decision entry, in that package's LLD when it's built (D-019). Every method takes a `context.Context`, so any call can be cancelled or given a timeout.

```go
// internal/health — depends on an HTTP doer, never on the network directly
type Doer interface {
    Do(*http.Request) (*http.Response, error) // *http.Client satisfies this
}
func (c *Checker) WaitHealthy(ctx context.Context, baseURL string, h appconfig.Health) error

// internal/container
type Runtime interface {
    Pull(ctx context.Context, image string) error
    Start(ctx context.Context, spec Spec) (ID string, err error)
    Stop(ctx context.Context, id string, grace time.Duration) error
    List(ctx context.Context, labels map[string]string) ([]Container, error)
    Events(ctx context.Context) (<-chan Event, <-chan error)
}

// internal/proxy
type Router interface {
    Route(ctx context.Context, app string, backends []Backend) error
}

// internal/reconcile — pure: no context, no I/O
func Plan(desired []model.DesiredApp, running []container.Container) []Action

// internal/queue
type BuildQueue interface {
    Enqueue(ctx context.Context, buildID int64) error
    Claim(ctx context.Context, workerID string) (Lease, error) // blocks until work or ctx done
    Renew(ctx context.Context, l Lease) error
    Finish(ctx context.Context, l Lease) error
}

// internal/store
type Store interface {
    Apps() AppRepo
    Builds() BuildRepo
    Releases() ReleaseRepo
    Deploys() DeployRepo
    Nodes() NodeRepo
    InTx(ctx context.Context, fn func(Store) error) error
}

// internal/logsink
type Sink interface {
    Write(ctx context.Context, stream StreamID, lines []Line) error
}
```

## 6. Contracts between programs

### 6.1 Control plane REST API (v1)

Every request is authenticated. The kind of token decides which endpoints a caller may use.

| Caller | Method & path | Purpose |
|---|---|---|
| GitHub | `POST /v1/webhooks/github` | Push event. HMAC signature required. |
| agent (node token) | `POST /v1/nodes/register` | First start: exchange the install token for a node token |
| agent | `POST /v1/nodes/{id}/heartbeat` | Every 5 s, with CPU, memory, disk and running containers |
| agent | `GET /v1/nodes/{id}/desired-state` | Every 2 s; returns the apps this node should run (below) |
| agent | `POST /v1/deploys/{id}/status` | Progress for one generation: starting, healthy, live, failed |
| builder (worker token) | `POST /v1/builds/{id}/status` | building, succeeded (+ image), failed. Lease token required (fencing). |
| api (service token) | `GET/POST /v1/apps`, `GET /v1/apps/{id}` | List, create, read apps |
| api | `PUT /v1/apps/{id}/env` | Set env vars and secrets |
| api | `GET /v1/apps/{id}/releases`, `POST /v1/apps/{id}/rollback` | Release history; roll back to a release |
| api | `POST /v1/apps/{id}/addons/postgres` | Provision a database for the app |
| api | `GET /v1/nodes` | Nodes and their health |

**Desired state** (the most important contract: agent and control plane must agree on it exactly):
```json
{
  "node_id": 3,
  "apps": [
    {
      "app": "my-api",
      "generation": 7,
      "release_id": 42,
      "image": "registry.local/my-api:3f9c2e1",
      "config": { "port": 8080, "instances": 2, "health": { "...": "..." }, "resources": { "...": "..." } },
      "env": { "NODE_ENV": "production" }
    }
  ]
}
```
The agent acts only when an app's `generation` is higher than the last one it applied (ARCHITECTURE §2.3).

### 6.2 GraphQL API (api → web)

```graphql
type Query {
  apps: [App!]!
  app(id: ID!): App
  nodes: [Node!]!
  buildLog(buildId: ID!, after: Int): [LogLine!]!
}
type Mutation {
  createApp(input: CreateAppInput!): App!
  setEnv(appId: ID!, vars: [EnvVarInput!]!): App!
  rollback(appId: ID!, releaseId: ID!): Deploy!
  provisionDatabase(appId: ID!): App!
}
type Subscription {
  deployEvents(appId: ID!): DeployEvent!   # live status, from Redis pub/sub
  buildLogStream(buildId: ID!): LogLine!   # live log lines
}
```

### 6.3 Storage contracts
PostgreSQL tables, MongoDB collections and Redis keys are defined in ARCHITECTURE §5. Only the package that owns a store touches it:

| Store | Owner |
|---|---|
| PostgreSQL | `store/postgres` (controlplane only) |
| Redis queue and locks | `queue/redisqueue` |
| Redis pub/sub | `logsink/redissink` (write), api (read) |
| MongoDB | `logsink/mongosink` (write), api (read) |

## 7. Node.js API and Next.js dashboard layout

```
api/                          web/
├── src/                      ├── app/                    (Next.js App Router)
│   ├── schema.graphql        │   ├── login/
│   ├── resolvers/            │   ├── apps/
│   ├── datasources/          │   │   ├── page.tsx         apps list
│   │   ├── controlPlane.ts   │   │   └── [id]/            app detail, releases, env, logs
│   │   └── logs.ts           │   ├── deploys/[id]/        build log + timeline
│   ├── pubsub.ts             │   └── nodes/
│   ├── auth/                 ├── lib/graphql/             client + generated types
│   └── server.ts             └── components/
└── test/
```
Same rules as the Go code: resolvers are thin, data sources hide where the data comes from, and tests use fake data sources. Detailed layout is decided at M4.

## 8. Cross-cutting conventions (Go)

| Topic | Convention |
|---|---|
| Errors | Return `error`; wrap with `fmt.Errorf("doing X: %w", err)`; typed errors (like `appconfig.FieldError`) where callers need to branch; check with `errors.Is` / `errors.As` |
| Context | First parameter of every function that does I/O or can block |
| Logging | `log/slog`, JSON, one logger passed in; no global loggers inside packages |
| Configuration | Programs read env vars in `cmd/*` only and pass plain values down |
| Time | Use the standard `time` and `context` APIs directly. Unit tests run inside `testing/synctest` bubbles, so waits and deadlines take no real time (D-020) |
| Shutdown | Every program stops cleanly on SIGTERM: stop taking work, finish in-flight work, exit |
| Tests | Black-box `package x_test`; table-driven; fakes for ports; integration tests behind `//go:build integration` |
| Comments | Intent, invariants (`// INVARIANT:`), and surprises (`// WHY:`) |

## 9. Build order

| Milestone | Packages |
|---|---|
| **M1** (one server, zero-downtime switch) | ✅ appconfig → 🔜 health → container + docker → proxy + nginx → agent (local mode, reads a file instead of the control plane) |
| **M2** (push deploys end to end) | model, webhook, secrets, store + postgres, queue + redisqueue, controlplane + httpapi, cpclient, build + gitsrc, logsink |
| **M3** (self-healing) | reconcile, agent loop against the control plane, rollback |
| **M4** (dashboard) | api, web, logsink fanout + redissink |
| **M5** (add-ons, install, demo) | postgres add-ons, `deploy/install-agent.sh`, metrics |

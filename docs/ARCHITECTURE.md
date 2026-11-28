# Skiff — Architecture

See [REQUIREMENTS.md](REQUIREMENTS.md) for what the system must do. This document covers how.

## 1. Components

```mermaid
flowchart TB
    GH[GitHub] -- "push webhook (HMAC)" --> CP
    User((Developer)) --> UI

    subgraph Dashboard
        UI["Next.js dashboard<br/>(TypeScript)"] -- GraphQL --> GQL["GraphQL API<br/>(Node.js, Apollo)"]
    end

    subgraph ControlPlane["Control plane"]
        CP["Control plane API<br/>(Go)"]
        BW["Build workers<br/>(Go, N replicas)"]
    end

    GQL -- "REST (writes, app state)" --> CP
    GQL -- "reads logs" --> MDB
    GQL -- "subscribes to live events" --> RD

    CP <--> PG[("PostgreSQL<br/>apps, releases,<br/>deploys, nodes")]
    CP -- "enqueue build" --> RD[("Redis<br/>build queue, locks,<br/>pub/sub")]
    BW -- "claim build (lease)" --> RD
    BW -- "build status" --> CP
    BW -- "build logs" --> RD
    BW -- "build logs" --> MDB[("MongoDB<br/>build + runtime logs,<br/>events (TTL)")]
    BW -- "docker push" --> REG[("Image registry<br/>registry:2")]

    subgraph Node["App server (Rocky Linux 9)"]
        AG["Node agent<br/>(Go, systemd)"]
        NG["Nginx"]
        C1["app v1 (blue)"]
        C2["app v2 (green)"]
        AG -- "Docker API" --> C1
        AG -- "Docker API" --> C2
        AG -- "write upstream + reload" --> NG
        NG --> C1
        NG --> C2
    end

    AG -- "poll desired state, heartbeat,<br/>report status (HTTPS + node token)" --> CP
    AG -- "docker pull" --> REG
    AG -- "runtime logs" --> MDB
    Internet((Users)) --> NG
```

| Component | Language | Owns | Why it exists |
|---|---|---|---|
| **Control plane API** | Go | PostgreSQL | Single source of truth for apps, releases, deploys and nodes. Receives webhooks. All writes go through it. |
| **Build workers** | Go | — | Turn a commit into an image. Stateless, so you can run several. |
| **Node agent** | Go | Containers + Nginx config on its server | Makes the server match the desired state from the control plane. |
| **GraphQL API** | Node.js | — | One API for the dashboard. Combines control-plane data with logs and live events. |
| **Dashboard** | Next.js | — | UI. |
| **PostgreSQL** | — | — | Relational, transactional state. Deploys need row locks (`FOR UPDATE SKIP LOCKED`) and generation checks. Release configs are stored as `jsonb`. |
| **MongoDB** | — | — | High-volume, append-only logs and events. TTL indexes expire old entries. |
| **Redis** | — | — | Build queue, per-app locks, live log fan-out. Nothing in Redis is the only copy of important data. |
| **Registry** | — | — | Stores images so any node can pull any release, and rollbacks need no rebuild. |

## 2. Key design decisions

1. **Desired state, not commands.** The control plane never tells an agent "start container X". It records "app A should run release 42 with 2 instances". The agent compares that with what is actually running and fixes the difference. A crashed agent just compares again when it restarts. This is the same idea as Kubernetes controllers.
2. **Agents pull; the control plane never connects to nodes.** Agents poll every 2 s over HTTPS. Nodes can sit behind NAT or a firewall, and a slow node can't block the control plane.
3. **Generation numbers stop stale deploys.** Each app has a `generation` that goes up by one on every new desired release. The agent only acts on a generation higher than the last one it applied, and the control plane rejects status reports for old generations.
4. **PostgreSQL is the source of truth; Redis is only for speed.** If Redis is lost, a recovery job re-queues every build that PostgreSQL says is `queued` or `building` without a live lease.
5. **Leases for builds.** A worker claims a build with a Redis key `lock:app:{id}` set with `NX` and a 30 s expiry, and renews it every 10 s. If the worker dies, the lease expires and the build becomes claimable again. Each lease carries a token, and the control plane rejects status updates from an expired token (fencing).
6. **Blue-green at the Nginx level.** Each app gets an Nginx upstream file. Switching traffic means rewriting that file and running `nginx -s reload`, which lets in-flight requests finish on the old workers.

## 3. Deploy flow

```mermaid
sequenceDiagram
    autonumber
    participant GH as GitHub
    participant CP as Control plane
    participant DB as PostgreSQL
    participant R as Redis
    participant W as Build worker
    participant REG as Registry
    participant A as Node agent
    participant N as Nginx

    GH->>CP: push webhook
    CP->>CP: verify HMAC signature
    CP->>DB: insert build (queued)
    CP->>R: enqueue build id
    W->>R: claim build (lease, per-app lock)
    W->>CP: status = building
    W->>W: git clone @sha, docker build
    W-->>R: publish log lines (live)
    W->>REG: docker push app:sha
    W->>CP: status = succeeded, image = app:sha
    CP->>DB: insert release, set desired release, generation += 1
    A->>CP: poll desired state
    CP-->>A: app A → release 42, generation 7
    A->>REG: docker pull app:sha
    A->>A: start green containers
    loop until 3 checks pass or 60 s timeout
        A->>A: GET /health on green
    end
    A->>N: point upstream at green, reload
    A->>A: wait 10 s drain, stop blue
    A->>CP: report generation 7 = live
    CP->>DB: deploy = live
```

If health checks fail at step 16, the agent stops the green containers, leaves Nginx on blue and reports `failed`. The control plane then resets the desired release to the previous live one.

## 4. Deploy state machine

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> building: worker claims lease
    building --> queued: lease expired (worker died)
    building --> build_failed: docker build error / timeout
    building --> releasing: image pushed
    releasing --> starting: agent picked up generation
    starting --> health_checking
    health_checking --> switching: 3 checks passed
    health_checking --> deploy_failed: timeout
    switching --> live: traffic on green, blue drained
    queued --> cancelled: newer push for same app
    live --> superseded: newer release live
    build_failed --> [*]
    deploy_failed --> [*]
    superseded --> [*]
    cancelled --> [*]
```

## 5. Data model

### PostgreSQL (control plane)

```mermaid
erDiagram
    APP ||--o{ BUILD : has
    APP ||--o{ RELEASE : has
    APP ||--o{ ENV_VAR : has
    APP ||--o| ADDON_DB : has
    BUILD ||--o| RELEASE : produces
    RELEASE ||--o{ DEPLOY : "rolled out by"
    NODE ||--o{ DEPLOY : runs

    APP {
        bigint id PK
        text name UK
        text repo_url
        text branch
        bigint desired_release_id FK
        bigint generation
        timestamptz created_at
    }
    BUILD {
        bigint id PK
        bigint app_id FK
        text commit_sha
        text status
        text lease_token
        timestamptz started_at
        timestamptz finished_at
    }
    RELEASE {
        bigint id PK
        bigint app_id FK
        bigint build_id FK
        text image
        jsonb config "parsed skiff.yaml"
        timestamptz created_at
    }
    DEPLOY {
        bigint id PK
        bigint release_id FK
        bigint node_id FK
        bigint generation
        text status
        timestamptz updated_at
    }
    NODE {
        bigint id PK
        text hostname
        text token_hash
        timestamptz last_heartbeat
        jsonb stats
    }
    ENV_VAR {
        bigint id PK
        bigint app_id FK
        text key_name
        bytea value_encrypted
        boolean is_secret
    }
    ADDON_DB {
        bigint id PK
        bigint app_id FK
        text db_name
        bytea credentials_encrypted
    }
```

### MongoDB (logs and events)

| Collection | Document | Index |
|---|---|---|
| `build_logs` | `{ buildId, seq, ts, line }` | `{ buildId: 1, seq: 1 }`, TTL on `ts` = 14 days |
| `runtime_logs` | `{ appId, releaseId, containerId, stream, ts, line }` | `{ appId: 1, ts: -1 }`, TTL on `ts` = 7 days |
| `events` | `{ appId, type, generation, ts, detail }` | `{ appId: 1, ts: -1 }` |

### Redis keys

| Key | Type | Purpose |
|---|---|---|
| `builds:queue` | Stream | Pending build ids; consumer group `workers` |
| `lock:app:{appId}` | String, `NX` + TTL 30 s | One build per app; value = lease token |
| `logs:build:{buildId}` | Pub/sub channel | Live build log lines |
| `events:app:{appId}` | Pub/sub channel | Live deploy status for the dashboard |

## 6. `skiff.yaml`

```yaml
name: my-api
port: 8080
instances: 2
health:
  path: /health
  interval: 2s
  timeout: 1s
  healthy_after: 3
resources:
  cpu: "0.5"
  memory: 256m
env:
  NODE_ENV: production
```

## 7. Failure handling

| Failure | Detection | Response |
|---|---|---|
| Build worker dies | Lease not renewed for 30 s | Build returns to the queue; another worker claims it. Old worker's late reports are rejected by lease token. |
| Redis down | Connection errors | Control plane keeps accepting webhooks into PostgreSQL. A recovery job re-queues pending builds when Redis is back. Live logs pause; stored logs are unaffected. |
| Agent dies mid-deploy | systemd restarts it | Agent lists running containers by label (`skiff.app`, `skiff.generation`), compares with desired state, removes orphans and resumes. |
| App container crashes | Docker event stream | Agent restarts it; repeated crashes (5 in 2 min) mark the release unhealthy. |
| New release unhealthy | Health checks time out | Traffic stays on blue; desired release reset to the last live one. |
| Node offline | No heartbeat for 30 s | Marked offline in the dashboard. (Moving apps to another node is v2.) |
| Control plane down | Agent polls fail | Agents keep running the current state; nothing stops. Webhooks are retried by GitHub. |

## 8. Security

- **Webhooks:** `X-Hub-Signature-256` checked with a constant-time compare.
- **Agents:** each node gets a random token at install time; only its SHA-256 hash is stored.
- **Dashboard:** bcrypt passwords, JWT in an HTTP-only, `SameSite=Strict` cookie.
- **Secrets:** AES-256-GCM, with the key from an environment variable that is never stored in PostgreSQL.
- **Containers:** run as non-root, `--read-only` where possible, CPU and memory limits from `skiff.yaml`, no Docker socket inside app containers.

## 9. Repository layout

```
skiff/
├── cmd/
│   ├── controlplane/     # Go: API server
│   ├── builder/          # Go: build worker
│   └── agent/            # Go: node agent
├── internal/             # shared Go packages (store, queue, reconcile, nginx, docker)
├── api/                  # Node.js GraphQL API
├── web/                  # Next.js dashboard
├── deploy/
│   ├── docker-compose.yml
│   ├── install-agent.sh  # Bash: Rocky Linux node setup
│   └── nginx/
├── migrations/           # PostgreSQL schema
├── loadtest/             # k6 scripts for the proof tests
├── docs/
└── .github/workflows/    # CI: lint, test, build images
```

## 10. Development and test environments

| Where | What runs there |
|---|---|
| Windows 11 (main dev machine) | Editing, unit tests (fakes behind interfaces, no infrastructure), dashboard development |
| Rocky Linux 9 VM | Agent integration tests (real Docker, Nginx, systemd) and proof tests. Clone the VM to simulate several servers. |
| Rocky Linux 9 on bare metal | Final run of load and proof tests before publishing numbers |

Test layers:
- **Unit:** `go test ./...` runs everywhere in seconds.
- **Integration:** `go test -tags integration ./...` needs Docker, plus PostgreSQL and Redis from `deploy/docker-compose.yml`. Agent integration tests run on Rocky Linux.
- **Proof:** k6 scripts and failure scripts in `loadtest/`, run against a full deployment.

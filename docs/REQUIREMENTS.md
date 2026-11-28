# Skiff — Requirements

> Working name. Skiff is a self-hosted deployment platform: push code to GitHub, and Skiff builds a Docker image, deploys it to a Linux server with zero downtime, routes traffic to it and streams its logs to a dashboard.

## 1. Goals

1. Deploy any Dockerised web app from a GitHub push with no manual steps.
2. Never drop a request during a deploy.
3. Recover on its own from crashed containers, crashed agents and failed builds.
4. Show every build, deploy and log line in a web dashboard in real time.

## 2. Non-goals (v1)

- Kubernetes, autoscaling, multi-region.
- Custom domains with automatic TLS (planned for v2).
- Multi-user organisations and billing. One admin account is enough.
- Building apps without a Dockerfile (no buildpacks).

## 3. Users

| User | Needs |
|---|---|
| **Developer** | Connect a repo, push code, see whether the deploy worked, read logs, roll back. |
| **Operator** (same person in v1) | Add a server, see its health, see what is running where. |

## 4. Functional requirements

### Apps and configuration
| ID | Requirement |
|---|---|
| FR-1 | Create an app by giving a name, a GitHub repo URL and a branch. |
| FR-2 | Each repo holds a `skiff.yaml` that sets the port, health-check path, CPU and memory limits, and the number of instances. |
| FR-3 | Set environment variables and secrets per app. Secrets are encrypted at rest and never shown again after saving. |
| FR-4 | Provision a PostgreSQL database for an app with one action. Its connection string is injected as `DATABASE_URL`. |

### Builds
| ID | Requirement |
|---|---|
| FR-5 | A push to the tracked branch triggers a build through a GitHub webhook. The webhook signature (HMAC-SHA256) is verified. |
| FR-6 | A builder clones the repo at the pushed commit, runs `docker build` and pushes the image to the internal registry, tagged with the commit SHA. |
| FR-7 | Only one build runs per app at a time. A newer push for the same app cancels the older queued build. |
| FR-8 | Build logs stream live to the dashboard and are stored for 14 days. |
| FR-9 | A build that runs longer than 15 minutes is stopped and marked failed. |

### Deploys
| ID | Requirement |
|---|---|
| FR-10 | After a successful build, Skiff deploys the new image with a blue-green switch: start new containers, pass health checks, switch traffic, drain old containers, stop them. |
| FR-11 | If the new containers fail health checks, traffic stays on the old version and the deploy is marked failed. |
| FR-12 | Roll back to any of the last 10 successful releases with one action. Rollback reuses the stored image and does not rebuild. |
| FR-13 | Restart a crashed container automatically. |
| FR-14 | Runtime logs (stdout/stderr) stream live to the dashboard and are stored for 7 days. |

### Servers (nodes)
| ID | Requirement |
|---|---|
| FR-15 | Add a server by running one Bash install script on a fresh Rocky Linux 9 machine. It installs Docker, Nginx and the agent as a systemd service. |
| FR-16 | Each agent sends a heartbeat every 5 s. A node with no heartbeat for 30 s is marked offline. |
| FR-17 | The dashboard shows each node's CPU, memory, disk and running containers. |

### Dashboard
| ID | Requirement |
|---|---|
| FR-18 | Log in with email and password. Sessions use JWT in an HTTP-only cookie. |
| FR-19 | Pages: apps list, app detail (releases, env vars, logs), deploy detail (build log, timeline), nodes. |
| FR-20 | Deploy status updates appear without a page refresh. |

## 5. Non-functional requirements

| ID | Area | Target |
|---|---|---|
| NFR-1 | Zero downtime | 0 failed requests during a deploy under a 200 req/s k6 load test. |
| NFR-2 | Deploy speed | Under 20 s from "image ready" to "traffic switched" for a small app. |
| NFR-3 | Recovery | A killed container is replaced within 10 s. A restarted agent restores the desired state within 30 s. |
| NFR-4 | Rollback | Traffic back on the previous release within 15 s. |
| NFR-5 | Correctness | No two builds for the same app run at once. No deploy is applied twice. Stale deploys never overwrite newer ones. |
| NFR-6 | Security | Webhooks signed; agent-to-control-plane traffic authenticated with a per-node token; secrets encrypted with AES-256-GCM; app containers run as non-root with CPU and memory limits. |
| NFR-7 | Observability | Every service exposes Prometheus metrics and structured JSON logs. |
| NFR-8 | Portability | The whole platform runs locally with one `docker compose up`. |
| NFR-9 | Quality | CI on every push: lint, unit tests, integration tests, image build. |

## 6. Proof tests

Like the job scheduler, every guarantee gets a test that breaks something on purpose and measures the result. These become the numbers on the resume.

| Test | How | Pass condition |
|---|---|---|
| Zero-downtime deploy | Run k6 at 200 req/s and trigger 20 deploys in a row | 0 failed requests (NFR-1) |
| Bad release | Deploy an image whose health check always fails | Traffic never leaves the old version (FR-11) |
| Container crash | `docker kill` an app container | Replaced in under 10 s (NFR-3) |
| Agent crash mid-deploy | `kill -9` the agent between "green started" and "traffic switched" | Agent restarts and finishes or cleanly abandons the deploy; no orphan containers |
| Duplicate builds | Send 10 webhooks for the same app within 1 s | Exactly 1 build runs (FR-7, NFR-5) |
| Stale deploy | Deliver deploy N after deploy N+1 | Deploy N is ignored (NFR-5) |
| Redis down | Stop Redis during a build | Build is retried after Redis returns; no build lost |

## 7. Milestones

| # | Scope | Done when |
|---|---|---|
| M1 | Go agent: run containers from `skiff.yaml`, health checks, Nginx switching | Zero-downtime test passes on one machine |
| M2 | Control plane, PostgreSQL schema, Redis build queue, builders, GitHub webhook | A push deploys end to end |
| M3 | Reconcile loop, rollback, crash recovery | All proof tests pass |
| M4 | GraphQL API, MongoDB logs, Next.js dashboard, live updates | Full flow usable from the browser |
| M5 | PostgreSQL add-ons, install script, CI/CD for Skiff itself, public demo on a Rocky Linux VM | Demo URL and load-test numbers ready for the resume |

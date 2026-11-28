# Skiff

A self-hosted deployment platform. Push to GitHub, and Skiff builds a Docker image, deploys it to a Linux server with zero downtime, routes traffic to it and streams its logs to a dashboard.

**Status:** early development. Milestone M1 (node agent) is in progress.

- [Requirements](docs/REQUIREMENTS.md)
- [Architecture](docs/ARCHITECTURE.md)

## Development

Requirements: Go 1.26+, GNU Make, Docker. On Windows, run `make` from Git Bash.

```bash
make help              # list targets
make test              # unit tests with the race detector
make ci                # format check + vet + unit tests (what CI runs)
make lint              # golangci-lint, if installed
make test-integration  # integration tests (need Docker)
```

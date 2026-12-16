# M0 report: Skeleton

**Branch:** `feat/m0-skeleton`
**Built by:** the lead alone (wave 0, no agents)
**Status:** done; PR open

## What was done
- Created a monorepo with `backend/` (Go), `web/` (React + TypeScript), `api/openapi.yaml` and `docs/`.
- **Go backend:**
  - Two programs: `api` (HTTP server) and `migrate` (runs once).
  - Packages: `config`, `db`, `httpapi`, `migrations`.
  - `GET /api/v1/healthz` and `/readyz`, with problem+json errors, request logging and panic recovery.
  - Graceful shutdown on SIGTERM.
- **Database:** the first goose migration enables `postgis` and `pg_trgm`. The migration files are embedded in the binary.
- **Web:** a Vite + React + TypeScript placeholder that shows the API status. nginx serves it and proxies `/api`.
- **Docker Compose:** db → migrate → api → web, all ports bound to localhost.
- **CI (GitHub Actions):** gitleaks secret scan, gofmt, `go vet`, golangci-lint, `go test -race`, web lint and build, and the Docker image builds.
- **Docs:** README, CHANGELOG (Unreleased), the [M0 module explainer](../modules/M0-skeleton.md), and this report.

## Verified
| Check | Result |
|---|---|
| `go vet`, `gofmt` | Clean |
| Unit tests (`config`, `httpapi`) | Pass |
| Integration test: migrations on real PostGIS (Testcontainers) | Pass; a second run does nothing |
| `npm run lint`, `npm run build` | Pass |
| `docker compose up` from an empty volume | All services up; `healthz` → ok, `readyz` → ready, through nginx too |
| Graceful shutdown (`docker compose stop api`) | Logs "shutting down", exit code 0 |
| golangci-lint | Pass locally (after the fix below) and in CI |
| `-race` | CI only (Linux) |

## Problems and solutions
| Problem | Solution |
|---|---|
| Go was not installed | You installed Go 1.27.5 with `winget install GoLang.Go` |
| Docker Desktop was not running | You started it |
| `migrate` failed with "connection refused" on the first `compose up` | On first startup, the PostGIS image runs a temporary Postgres that only listens on an internal socket, and the health check passed against it. The health check now uses `pg_isready -h 127.0.0.1` (TCP), so it only passes once the real server is up. Verified from an empty volume. |
| First CI run: golangci-lint (`errcheck`) failed on two `defer db.Close()` calls that ignored the returned error | Discard the error explicitly with `defer func() { _ = db.Close() }()`, and `t.Cleanup` in the test. golangci-lint is now installed locally (`go install`) and runs before every push. |
| `-race` needs a C compiler (cgo) and doesn't run on this Windows setup | It runs in CI on Linux instead. Locally we use `go test ./...`. |

## Changes from the plan
- **Versions pinned** (the plan named none): Go 1.27, Node 24 (LTS), PostgreSQL 17 + PostGIS 3.5. React 19, Vite 8 and TypeScript 7 come from the current Vite template.
- **Linter:** the current Vite template uses **oxlint** instead of ESLint. It's faster and needs no config, so I kept it.
- **One backend image for both programs:** Compose picks which binary runs. This is simpler than two Dockerfiles.
- **Wave 0 is split in two:** M0 covers the skeleton only. The contracts (static-data schema, the full `openapi.yaml`, the Go interfaces) come next, still built by me, before any agent starts.
- **Added to the process:** a module explainer and a report per milestone (this file).
- **The repo is public, not private** (your decision). To make that safe:
  - gitleaks scans the full history in CI. The history was also scanned locally before the first push: no leaks.
  - GitHub secret scanning and push protection are on.
  - Commits use your GitHub no-reply email, set for this repo only.
- **CI actions updated** to their current major versions (checkout v7, setup-go v7, setup-node v7, golangci-lint-action v9, gitleaks-action v3).
- **CD deferred:** a release workflow at v0.1.0, and any live demo is your decision after that. See PLAN §10b.

## Open items / next
1. Your review and merge of PR #1. All CI checks are green.
2. Wave 0, part 2: the contracts (static-data schema, the full `openapi.yaml`, the Go interfaces), on a new branch.

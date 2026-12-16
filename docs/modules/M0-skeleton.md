# M0: Skeleton

**Goal:** an app that runs end to end and does almost nothing yet. It proves
that the browser, nginx, Go API and PostGIS are connected, and that CI checks every push.

Reading time: about 20 minutes. Read the files in the order of the sections below.

---

## 1. What runs (docker-compose.yml)

```mermaid
flowchart LR
    B([Browser :3000]) --> W[web: nginx]
    W -->|/api/*| A[api: Go]
    A --> D[(db: PostGIS)]
    M[migrate: runs once] --> D
```

- **Start order:** `db` becomes healthy, then `migrate` runs and exits, then `api` starts.
- **Ports:** all bound to `127.0.0.1`, so only your machine can reach them.
- **One image, two programs:** `api` and `migrate` use the same backend image and only differ in which binary they run.

## 2. Go package layout (`backend/`)

| Path | Role |
|---|---|
| `cmd/api/main.go` | Program: HTTP server |
| `cmd/migrate/main.go` | Program: apply migrations, then exit |
| `internal/config` | Read env vars into a `Config` struct |
| `internal/db` | Open the pgx connection pool |
| `internal/httpapi` | Routes, handlers, middleware, error format |
| `internal/migrations` | SQL migration files + goose runner |

- **`cmd/<name>`:** each folder holds one `main` package, which compiles to one binary.
- **`internal/`:** the Go compiler forbids code outside this module from importing anything under it. Your packages stay private without needing any access modifiers.
- **Python comparison:** a package is a folder, roughly like a Python package, but every file in the folder shares one namespace.

## 3. Go idioms in this module

**Errors are values** ([config.go](../../backend/internal/config/config.go)):
```go
cfg, err := config.FromEnv(os.Getenv)
if err != nil {
    return err
}
```
- Functions return an `error` as their last value. There are no exceptions, so you see every way a call can fail right at the call site.
- `fmt.Errorf("DATABASE_URL: %w", ErrMissing)` *wraps* an error, adding context while keeping the original. Later, `errors.Is(err, ErrMissing)` can still find it. That's roughly like `raise X from Y`, but done with plain values.

**`main` calls `run()`** ([cmd/api/main.go](../../backend/cmd/api/main.go)):
- `run()` returns an error, and `main` prints it and exits.
- The reason: `os.Exit` skips `defer` statements, so it's called in exactly one place.

**Explicit wiring:**
- `main` builds the config, then the logger, the pool and the handler, passing each one to the next by hand.
- This replaces FastAPI's `Depends`: no framework and no magic. You can read the whole dependency graph top to bottom in one function.

**Interfaces are implicit and defined where they're used** ([server.go](../../backend/internal/httpapi/server.go)):
```go
type Pinger interface { Ping(ctx context.Context) error }
```
- The HTTP package only needs `Ping`, so it declares just that.
- `*pgxpool.Pool` satisfies the interface without ever mentioning it.
- Tests pass a three-line fake instead of a database.

**context:**
- Every request carries a `context.Context`.
- `context.WithTimeout(r.Context(), 2*time.Second)` cancels the database ping if 2 seconds pass or the client disconnects.
- `signal.NotifyContext` cancels a context when you press Ctrl+C or Docker sends SIGTERM. That triggers a graceful shutdown: running requests finish, and no new ones are accepted.

**A first goroutine and `select`:**
- `main.go` runs the server in a goroutine.
- `select` waits for whichever comes first: a server error or a shutdown signal.

**Middleware is just functions** ([middleware.go](../../backend/internal/httpapi/middleware.go)):
- A middleware is `func(http.Handler) http.Handler`.
- Struct embedding (`statusRecorder` embeds `http.ResponseWriter`) reuses every method and overrides only one.

## 4. Endpoints

| Endpoint | Meaning |
|---|---|
| `GET /api/v1/healthz` | Process is alive (no DB) |
| `GET /api/v1/readyz` | DB reachable; `503` + problem+json if not |

The contract is in [api/openapi.yaml](../../api/openapi.yaml).

## 5. Database

- [00001_extensions.sql](../../backend/internal/migrations/00001_extensions.sql) enables `postgis` and `pg_trgm`. There are no tables yet.
- The migration files are embedded in the binary with `//go:embed *.sql`.

## 6. Tests

- **Unit tests:** [config_test.go](../../backend/internal/config/config_test.go) and [server_test.go](../../backend/internal/httpapi/server_test.go).
  - They are table-driven: a slice of cases and one loop.
  - `httptest` lets handlers run without opening a network port.
- **Integration test:** [migrations_test.go](../../backend/internal/migrations/migrations_test.go) starts a real PostGIS in Docker (Testcontainers) and runs the migrations twice. The second run must do nothing.
- `go test -short ./...` skips the Docker test.

## 7. CI (`.github/workflows/ci.yml`)

Runs on every push, tag and pull request:
- **backend:** formatting check (gofmt), `go vet`, golangci-lint, `go test -race`.
- **web:** lint, plus a TypeScript typecheck and build.
- **images:** `docker compose build`.

## Questions to test yourself
1. Why does `readyz` touch the database but `healthz` doesn't?
2. What would break if `Pinger` were defined in the `db` package instead?
3. What does `%w` do that `%v` doesn't?

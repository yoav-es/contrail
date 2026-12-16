New portfolio project. Read all of this before doing anything.

## The project
A flight-information web app (my own portfolio project, not an assignment):
- Flight routes drawn on an interactive 3D globe
- Flight data in tables
- 2D charts with additional data
- Data read from PostgreSQL

Stack (decided):
- Backend: Go. NOT Java, even though the original brief said Spring Boot.
  Suggested: standard library net/http (Go 1.22+ routing) or chi, pgx + sqlc
  for PostgreSQL, goose or golang-migrate for migrations, Testcontainers for
  tests against a real PostgreSQL.
- Frontend: React with TypeScript, a 3D globe library and a chart library
  (propose options; don't pick silently).
- Everything runs with Docker Compose.

Open question to settle first, with me: is it closer to Skyscanner (searching
flights, routes, airlines, prices; data from the OpenFlights datasets) or
Flightradar24 (live aircraft positions; data from the OpenSky Network API)?
Use our own visual design, never a copy of either site.

## Why I'm doing it
To diversify my portfolio beyond Python (my main project, TankIQ, is FastAPI +
PostgreSQL + Vue + Docker). My focus is backend and systems; frontend matters
less to me, so keep the React side solid but simple. I'm learning Go here, so
explain Go idioms the first time they appear (errors as values, interfaces,
goroutines, context, package layout).

## How we work
- Team of agents: you are the lead. Do the design and core work in the open
  so I can follow it. Use subagents only where they pay off: parallel,
  independent parts once their interface is agreed; research; and an
  independent reviewer/tester per feature (tests written from the spec
  without seeing the implementation). Tell me before starting several agents
  or a workflow, and roughly what it will cost.
- Start with a plan: architecture, data source, API endpoints, database
  schema, milestones. Wait for my OK before building.
- Explain in short points; I'm learning.
- Fix clear errors directly; consult me on new issues or design choices.
- Before a remark of mine changes the structure (a new repo, a split, a new
  service), ask "idea or build?".
- Test, then push, then check every CI run on the commit, tags included.

## Rules
- Git: commit subject plus a short body; changes collect under "Unreleased" in
  CHANGELOG.md; a version and tag only on a release commit. Commit or push
  only when I ask. Work on branches, merge through PRs.
- Test and demo accounts use placeholder names (dummy1, dummy2), never real
  names. Keep my email private.
- Nothing goes public (repo visibility, posts) without my approval.
- Never run anything on my Intel Arc GPU (xpu) without asking: it freezes the
  laptop. CPU only.
- Respect the data source's license and rate limits; keep API keys in .env,
  never in git.

First step: confirm you understand, ask me the Skyscanner vs Flightradar24
question, then propose the plan.
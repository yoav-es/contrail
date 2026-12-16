# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Project skeleton: Go backend (`api`, `migrate`), React web placeholder,
  Docker Compose with PostgreSQL + PostGIS.
- Health endpoints `GET /api/v1/healthz` and `GET /api/v1/readyz`.
- First migration enabling the `postgis` and `pg_trgm` extensions (goose).
- CI workflow: secret scanning (gitleaks), Go vet, lint and tests; web lint,
  typecheck and build; image builds.
- Project plan (`docs/PLAN.md`) and module docs (`docs/modules/`).
- `CONTRIBUTING.md`: Conventional Commits, squash-merged PRs, release and
  tagging steps; commitlint and PR-title checks in CI.

### Changed
- Secret scanning runs the gitleaks CLI over the full history instead of the
  gitleaks GitHub Action.

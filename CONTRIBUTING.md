# Contributing

These rules apply to everyone who commits here, people and agents alike.

## Branches and pull requests
- Never commit directly to `main`. Branch from it:
  `feat/<topic>`, `fix/<topic>`, `docs/<topic>`, `ci/<topic>`, `test/<topic>`.
- One concern per PR. PRs are **squash-merged**, and the PR title becomes the
  commit subject on `main`, so the PR title must follow the format below.
- CI must be green before merging: the CI workflow, plus the Commits workflow
  (commitlint and the PR-title check).
- Add user-visible changes to `CHANGELOG.md` under **Unreleased** in the same PR.

## Commit messages

[Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/)
plus the [seven rules](https://cbea.ms/git-commit/):

```
<type>(<scope>): <description>

<body: what changed and why, not how; lines wrapped at 72 characters>

<footers>
```

**Subject line**
- `type(scope): description`, at most 72 characters in total (aim for about 50).
- The description is in the imperative mood, starts lowercase and has no
  final period. It should complete the sentence "If applied, this commit will ___".
- The scope is optional.

**Body**
- Separate it from the subject with a blank line.
- Explain the *what* and *why*. The diff already shows the *how*.

**Footers**
- `Refs: #12` to link an issue.
- `BREAKING CHANGE: <what breaks>` for a breaking change, or `!` after the
  type/scope (`feat(api)!: ...`).
- `Co-Authored-By: Name <email>`.

**One logical change per commit.** If the subject needs "and", split the commit.

| Type | Use for | Version bump | CHANGELOG section |
|---|---|---|---|
| `feat` | New behavior for users or API clients | minor | Added |
| `fix` | Bug fix | patch | Fixed |
| `perf` | Faster, same behavior | patch | Changed |
| `refactor` | Restructure, same behavior | none | n/a |
| `test` | Tests only | none | n/a |
| `docs` | Documentation only | none | n/a |
| `build` | Dependencies, Docker, build tooling | none | n/a |
| `ci` | CI workflows | none | n/a |
| `chore` | Anything else (release commits, housekeeping) | none | n/a |
| `revert` | Reverting a previous commit | depends | depends |

A `BREAKING CHANGE` footer or a `!` after the type means a **major** bump.
Before 1.0.0 it means a minor bump instead.

**Scopes:** `api`, `db`, `importer`, `web`, `live`, `ci`, `deps`, `docs`,
`reports`, `release`.

**Examples**
```
feat(api): add airport search endpoint

Search by IATA/ICAO code first, then fuzzy name match via pg_trgm,
with cursor pagination.

Refs: #7
```
```
fix(db): check errors from deferred Close calls
```

## Versions and releases
- [Semantic Versioning](https://semver.org/). Below 1.0.0, each milestone
  release bumped MINOR. From 1.0.0 the API is stable: a `feat` bumps MINOR,
  a `fix` bumps PATCH, and a breaking change needs a new MAJOR.
- **A tag only on a release commit:**
  1. A release PR titled `chore(release): vX.Y.Z` renames **Unreleased** in
     `CHANGELOG.md` to `[X.Y.Z] - YYYY-MM-DD` and sets the same version in
     `api/openapi.yaml` and `web/package.json` (then
     `npm install --package-lock-only` in `web/` for the lock file).
  2. After it merges, the merge commit gets an annotated tag `vX.Y.Z`.
  3. CI runs on the tag and must pass.
- Released: `v0.1.0` after M4 (static core), `v0.2.0` after M7 (live
  layer), `v1.0.0` after M8 (polish: the plan complete).

## Test data
Test and demo accounts use placeholder names (`dummy1`, `dummy2`). Never use
real names or personal email addresses.

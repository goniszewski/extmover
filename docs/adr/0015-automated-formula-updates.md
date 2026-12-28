# ADR-0015: Automated Homebrew Formula Updates

Date: 2026-12-23
Status: Accepted
Supersedes the formula section of ADR-0009 (manual placeholder replacement)

## Context

ADR-0009 left `Formula/extmover.rb` with a placeholder SHA-256
("to be replaced at release time"). A manual step is a stub waiting to
ship: forget it once and the tap serves a formula that cannot install.
Local and CI builds also produce different bytes (Go toolchain version
and build paths are embedded in the binary), so a locally computed
checksum cannot describe a CI-built release artifact.

## Decision

`scripts/formula.sh` is the single writer of the formula's `version` and
`sha256` fields:

- `update VERSION TARBALL` — rewrite both fields from a built tarball
  (idempotent; rejects dirty/git-describe versions and missing files).
- `check VERSION TARBALL` — verify a formula matches a tarball, no writes.
- `lint` — fail on placeholder stubs or malformed version/sha256 fields.

Release flow:

1. The maintainer tags a commit on `main` and pushes the tag.
2. The CI release workflow builds the artifacts with the tag version,
   verifies `SHA256SUMS`, then runs `formula.sh update` against the exact
   tarball it is about to publish and commits the result to `main`
   (`chore(formula): release vX.Y.Z`). If the update or lint fails, the
   release is not published.
3. The workflow creates the GitHub release with the binary, tarball, and
   `SHA256SUMS`.

Guards:

- `make formula-check` (lint) runs in CI on every push and pull request,
  so a stub can never be merged.
- `make formula VERSION=vX.Y.Z` runs the same update locally for tap
  testing; its output is a preview only and must not be committed — the
  CI workflow is authoritative.

## Consequences

- The tap always serves the real SHA-256 of the latest published release.
- A release that cannot update the formula fails loudly instead of
  publishing a stub.
- The formula commit lands on `main` after the tag is cut; the tag itself
  keeps the previous formula (standard for tap-based distribution, which
  tracks the default branch).
- The release workflow needs `contents: write` and assumes releases are
  cut from `main` (branch protection would block the push and fail the
  release loudly).

---

## Status update — 2026-12-26: the maintainer runs the update locally

Amendment to the Decision and Consequences sections above; the original
record is unchanged. `scripts/formula.sh` remains the single writer of
the formula's `version` and `sha256` fields — what changed is **who**
runs it and **where**.

**Decision (maintainer, 2026-12-26):** the hosted CI release workflow
was removed (it could never trigger — the workflow had no `tags`
filter — and hosted CI spending is now limited to a fast formula lint
on pull requests). Releases are cut locally:

1. The maintainer builds the release artifacts locally:
   `make dist VERSION=vX.Y.Z` (universal binary, tarball, `SHA256SUMS`)
   and optionally `make -C macos dmg`.
2. The maintainer runs
   `scripts/formula.sh update vX.Y.Z dist/extmover-vX.Y.Z-darwin-universal.tar.gz`
   by hand — this is now the authoritative update, replacing step 2 of
   the original release flow ("The CI release workflow … commits the
   result to main").
3. The maintainer commits the formula, tags, pushes, and uploads the
   release assets deliberately.

Superseded parts of this ADR:

- Release flow steps 1–3 (tag push triggers a CI build/publish) — no
  hosted workflow builds or publishes releases anymore.
- Guards: "`make formula-check` (lint) runs in CI on every push and
  pull request" — it now runs on **pull requests only** (the sole
  remaining hosted job); the local pre-push run per AGENTS.md is the
  primary guard.
- Guards: "`make formula VERSION=vX.Y.Z` … must not be committed — the
  CI workflow is authoritative" — inverted: the local run **is** the
  authoritative update now; commit its result.
- Consequences: "The formula commit lands on `main` after the tag is
  cut" and "The release workflow needs `contents: write` …" — no
  release workflow exists; the maintainer commits the formula update
  deliberately, before or with the tag.

Unchanged: local and CI builds still differ (Go toolchain and build
paths are embedded), so the checksum must always be computed from the
exact tarball that gets published — which is now the locally built one.

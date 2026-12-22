# ADR-0014: Transfer view offers only the modes the CLI implements

Date: 2026-12-22
Status: Accepted

## Context

The Manager window's Transfer view advertised three modes — "Move and
leave a link", "Move" ("relocates the item without leaving a symlink"),
and "Copy" ("the original stays in place") — but every mode executed the
same CLI `move` command, which always installs a symlink. A 2026-12-22
security review (tasks/backlog/006-security-review-findings.md, findings
2 and 3, CWE-440) confirmed the confirmation sheet promised semantics the
runner cannot deliver: a user confirming "Copy" watched their original
get relocated, replaced by a symlink, and reclaimed.

The CLI implements exactly two transfer shapes:

- `move <src> --to <disk>` — copy, verify, replace the original with a
  symlink, register the entry (the product's core loop).
- `restore <src> [--keep]` — copy the external copy back, verify, replace
  the symlink with the real data; `--keep` retains the external copy. The
  registry entry is removed either way.

A plain move-without-link and a tracked copy-that-leaves-the-original are
real features, but they change registry semantics (what does an entry
mean when no symlink exists?) and deserve their own design; they were not
implemented inside a hardening pass.

## Decision

The Transfer view offers exactly what the CLI implements, and says so in
the CLI's own terms:

- The mode picker is removed. "To a drive" is always move-and-link, with
  a static caption stating that.
- "To this Mac" is restore, with a "Keep the external copy afterwards"
  toggle mapping to `restore --keep`, labelled with the fact that the
  item leaves the registry either way.
- The destination-disk picker and the free-space header show only for
  "To a drive"; a restore returns each item to its own recorded original
  location, so no disk is chosen.
- The confirmation sheet's operation summary and warning are
  direction-aware and name the actual command semantics; the drop-zone
  description is direction-aware too.
- No silent fallbacks remain: `startTransfer` switches only on direction.

## Consequences

- Users can no longer confirm a "Copy" or plain "Move" that silently
  executes move-and-link. The two unimplemented modes are future CLI
  features (tracked as tasks/backlog), not UI options.
- The app's write seam and the CLI stay in lockstep by construction:
  every offered operation maps to a real command, and the CLI refuses
  anything else loudly.
- Related fix in the same pass: the app's write seam sent
  `--progress-json` to `restore` and `undo`, which the CLI rejected,
  breaking both workflows from the app entirely; the CLI now accepts the
  flag for both (see the commit fixing it).

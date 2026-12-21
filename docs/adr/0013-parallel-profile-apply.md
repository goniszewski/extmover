# ADR-0013: Parallel Profile Apply with Dependency Ordering

Date: 2026-12-21
Status: Accepted

## Context

`extmover profile apply` executed entries strictly sequentially, one
`mover.Move` per entry in file order. Profiles with many independent
relocations (a fresh Mac setup moving a dozen preset directories) paid
the full sum of copy and verify latencies, most of which is I/O wait
that could overlap. The backlog called for executing independent entries
concurrently with dependency ordering.

Two hazards shaped the design:

- **Nested sources.** A profile can list both `~/Foo` and `~/Foo/Bar`.
  Moving the parent first carries the child's real data inside the
  parent's move and strands the child's registry entry; moving the child
  first leaves a symlink the parent move preserves as-is. File order is
  therefore not a safe execution order for nested entries — the previous
  sequential loop could execute the hazardous order if the user listed
  the parent first.
- **Shared state under concurrency.** `mover.Move` touches the registry,
  the journal, pending-move records, manifests, and the backup caches.

## Decision

Add `extmover profile apply --parallel <n>` (default 1) and derive the
execution order from the sources themselves:

- `profiles.PlanSchedule` builds a dependency graph from path nesting:
  an entry whose source strictly nests another's must move **after** it
  (descendants first). Nesting is detected on cleaned, expanded
  spellings at path-component boundaries (`/foo/bar` does not nest
  `/foo/barley`) and is a strict partial order, so the schedule is
  always acyclic. Entries are grouped into levels; level 0 runs first.
- Levels execute sequentially; entries within a level are mutually
  independent and run concurrently up to `--parallel` workers. With the
  default `--parallel 1`, entries run inline in schedule order — for
  non-nested profiles this is byte-identical to the previous behavior,
  and nested profiles now always get the safe descendants-first order
  regardless of file order.
- An entry whose dependency did not complete is **skipped** with an
  explicit error rather than moved: relocating the ancestor would carry
  the child's unmoved data inside the parent's move. Independent
  entries still proceed, and failures are counted as before (exit 1).
- Results are reported in input order regardless of execution order, so
  output stays deterministic.

Concurrency safety was verified before enabling parallelism:

- Registry mutations and journal appends take exclusive **flock** locks
  and reload before mutating, so concurrent movers serialize briefly at
  the register step and can never clobber each other; no lock is held
  across a wait for another lock, so no deadlock cycle exists.
- Pending-move records and integrity manifests are per-operation ULID
  files; the backup status and exclusion caches are mutex-guarded.
- The race detector runs clean over the new concurrent tests, including
  an end-to-end test that applies a real profile with `--parallel 2`
  through the full command.

## Consequences

- Large independent profiles apply in roughly the time of their
  slowest entry per level instead of the sum, bounded by `--parallel`.
- Nested profiles are safer than before even at the default
  `--parallel 1`, because file order no longer decides execution order.
- The register/reclaim step of each move still serializes on the
  registry flock, so speedup comes from overlapping copy and verify
  phases, not from parallel registry writes.

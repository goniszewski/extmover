# Restore recovery and native qualification

Base: develop at 50405a9 (PR #3). The reporting change only describes move
residue. It does not repair it, reverify bytes, or imply power-loss durability.

## Covered by the local follow-up

Restore now exclusively reserves per-source staging, preserves interrupted
staging on retry, checks the recorded volume identity, and installs the
verified staged copy without overwriting a source that reappears. Synthetic
tests cover a second same-source restore, injected volume mismatch, and
process kills during copy and on either side of local publication. The
registry update and external cleanup are still not a single durable
restoration transaction; a power cut and physical volume swap are untested.

## Remaining safety gates before release

1. Rehearse native restore and undo interruption with a disposable HOME and synthetic
   fixtures: during staging, before publication, after publication and before
   registry update. Inspect repeatedly. Each cutoff must retain a recoverable
   copy and clearly identify the paths. Do not interpret process kills as
   proof of real power-loss durability.
2. Exercise cross-operation concurrency (restore/undo/repair) and
   overlapping source/volume pairs beyond two same-source restores. Refuse ambiguous overlap without overwriting an
   existing stage, source or destination. Exercise both CLI and engine.
3. On a disposable physical drive, match UUID before move; interrupt and
   inspect while detached, after renamed remount, and with a different
   UUID at the old name. No destructive operation should use the wrong volume.
4. Measure internal APFS container space reclaimed with a sufficiently
   large allocated fixture and an external device in a different container.
5. Extend native preservation tests to timestamps, ACLs, resource forks,
   hard links, sparse allocation, and ownership with owners enabled.

After the safety gates, build the read-only scanner (JSON, cancelable,
no automatic moves) and declarative presets. Defer applying profiles and
building SwiftUI until the recovery and CLI contracts are stable.

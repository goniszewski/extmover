# Mover integration tests

`internal/mover/mover_test.go` — currently missing.

**Scope**
- [ ] Happy path: move tmpdir → external tmpdir, verify symlink + registry entry
- [ ] Mid-move failure rollback: simulate rsync failure, confirm src is restored from backup
- [ ] Restore: verify external copy comes back, symlink removed, external deleted (non-keep)
- [ ] Restore --keep: external copy retained after restore
- [ ] Repair: broken symlink re-linked to new mount point

Use `t.TempDir()` for both src and dst; no real external disk needed.

## Resolution — DONE (verified 2026-12-22)

Coverage exists across the package's test files (verified against test
function names, full suite green at 433 tests):

- Happy path → `TestIntegration_MoveHappyPath` (integration_test.go)
- Mid-move failure rollback → covered by `TestMoveCancelDuringCopy`,
  `TestMoveRefusesWhenVolumeVanishesDuringCopy`,
  `TestRegistryFailureKeepsBothCopies`,
  `TestMoveRetainsOriginalOnLateDestinationDrift` (cancel/disconnect/
  reclaim tests) — source is preserved/restored on every injected failure
- Restore → `TestIntegration_RestoreNoKeep`
- Restore --keep → `TestIntegration_RestoreKeep`
- Repair → `TestIntegration_RepairRelinks`, `TestRepair`,
  `TestRepairRelinksAfterRemount`

Moved from backlog/ during task-board cleanup; the work predates the move.

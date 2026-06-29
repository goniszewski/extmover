# Mover integration tests

`internal/mover/mover_test.go` — currently missing.

**Scope**
- [ ] Happy path: move tmpdir → external tmpdir, verify symlink + registry entry
- [ ] Mid-move failure rollback: simulate rsync failure, confirm src is restored from backup
- [ ] Restore: verify external copy comes back, symlink removed, external deleted (non-keep)
- [ ] Restore --keep: external copy retained after restore
- [ ] Repair: broken symlink re-linked to new mount point

Use `t.TempDir()` for both src and dst; no real external disk needed.

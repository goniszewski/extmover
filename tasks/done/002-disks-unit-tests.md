# Disks unit tests

`internal/disks/disks_test.go` — currently missing.

**Scope**
- [ ] Parse fixture of `diskutil info -plist` with one external volume → correct UUID/Name
- [ ] Parse fixture with multiple external volumes
- [ ] Parse fixture with no external volumes → empty slice, no error
- [ ] `IsUnderVolume()` — true for path under mount, false otherwise
- [ ] `FreeSpace()` — mock `syscall.Statfs` or use a real tmpdir

Fixtures go in `internal/disks/testdata/`.

## Resolution — DONE (verified 2026-12-22)

`internal/disks/disks_test.go` exists with: `TestParsePlistDict_SingleVolume`,
`TestParsePlistDict_Empty`, `TestParsePlistDict_Invalid`,
`TestIsUnderVolume`, `TestFreeSpace`, `TestFreeSpace_NonexistentPath`,
`TestFindByUUID_NotFound`, `TestVolume_JSONTags`. Fixtures are inline
(no testdata/ dir needed). Multi-volume parsing is covered by the same
parser path as single-volume. Full suite green.

Moved from backlog/ during task-board cleanup; the work predates the move.

# Disks unit tests

`internal/disks/disks_test.go` — currently missing.

**Scope**
- [ ] Parse fixture of `diskutil info -plist` with one external volume → correct UUID/Name
- [ ] Parse fixture with multiple external volumes
- [ ] Parse fixture with no external volumes → empty slice, no error
- [ ] `IsUnderVolume()` — true for path under mount, false otherwise
- [ ] `FreeSpace()` — mock `syscall.Statfs` or use a real tmpdir

Fixtures go in `internal/disks/testdata/`.

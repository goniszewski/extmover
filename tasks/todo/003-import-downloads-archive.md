# Import Downloads/archives symlink

The `~/Downloads/archives` symlink was not picked up by `extmover import` because it points to `mac_mini_ext/Downloads-archive/` — a sub-path, not a top-level volume root.

**Steps**
- [ ] Run `extmover import ~/Downloads` and confirm the symlink appears in the checklist
- [ ] If still missing, check scanner logic: `internal/scanner/scanner.go` `IsUnderVolume()` — ensure sub-path targets are matched
- [ ] Import and verify with `extmover doctor`

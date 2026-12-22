# Verify Finder Quick Action

**Prerequisite:** run `killall Finder` to reload Services menu.

**Checklist**
- [ ] Right-click a folder in Finder → "Move to External" appears in context menu
- [ ] Selecting it moves the folder and creates symlink
- [ ] System notification appears on completion
- [ ] Entry appears in `extmover list`

## Ready for manual run — 2026-12-21

Fresh binary at `bin/extmover` (commit b775254). If the workflow is not
yet installed, run `./bin/extmover service install` first, then
`killall Finder` to reload the Services menu, and work through the
checklist above. Use a disposable test folder, not real data.

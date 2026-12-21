# TUI interactive smoke test

Run `extmover` and manually navigate all screens.

**Checklist**
- [ ] List screen shows 5 imported entries with correct status (OK)
- [ ] `/` filter narrows the list
- [ ] `d` opens disks panel — mac_mini_ext shows correct free/total
- [ ] `m` opens move wizard — all 4 steps render correctly
- [ ] `i` opens import screen — scan completes, checklist renders
- [ ] `?` opens help overlay
- [ ] `esc` returns to list from any screen
- [ ] `q` quits cleanly

## Ready for manual run — 2026-12-21

Fresh binary built at `bin/extmover` (commit b775254, includes the
2026-12-21 P3 features). Run `./bin/extmover` with no arguments to start
the TUI and work through the checklist above against your real registry.
Note: the checklist expects 5 imported entries — if your registry has a
different count, verify the statuses match what `extmover list` shows.

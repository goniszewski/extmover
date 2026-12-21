# TUI interactive smoke test — RUN 2026-12-21 (drive-by-agent, read-only)

Driven under tmux (real PTY, 120x40) with scripted keystrokes against the
real registry; every screen captured. Strictly read-only navigation: the
only write-keys (enter on move-confirm, enter/space on import-select,
enter/t on disks panel) were never sent. Post-session canary: registry.json
and journal.jsonl byte-identical (sha256 before/after), manifests 0,
pending-moves 0, nothing created on mac_mini_ext. Quit verified with
exit code 0.

Context: the registry was legitimately empty at run time (722 leaked test
fixtures cleaned with the user's approval; real entries had been restored
per the journal), so the "5 imported entries" expectation is N/A.

**Checklist results**
- [~] List screen shows 5 imported entries with correct status (OK)
      — N/A (registry empty by decision); list screen renders correctly:
      header, "0 entries", empty-state hint, footer key help.
- [x] `/` filter narrows the list — filter input opens (`filter: > …`),
      accepts typed text, esc closes and returns to the list. (Narrowing
      itself is covered by internal/ui list filter unit tests; nothing
      to narrow with 0 entries.)
- [x] `d` opens disks panel — renders Claude (473.2MB/1.6GB, 70%, low)
      and mac_mini_ext (837.3GB/931.3GB GiB = 899049103360/999995129856
      bytes, matching `disks --json` exactly), 10% used, status ok.
- [~] `m` opens move wizard — steps 1-3 render correctly: source path
      input (placeholder + enter/esc hint), disk select (2 items with
      free/total per disk), confirm (source, destination, disk,
      "enter to move • esc to cancel"; read-only plan check completed).
      Step 4 (progress) only renders during a real move and was NOT
      executed — no move was confirmed, to protect real data.
- [x] `i` opens import screen — scan completes (walks $HOME +
      /Applications, ~2.5 min), renders "Found 71 candidate(s)" as a
      checkbox list with truncated paths and target disk.
- [x] `?` opens help overlay — full key-bindings list renders.
- [x] `esc` returns to list from any screen — verified from disks,
      move wizard (all steps), import, and help.
- [x] `q` quits cleanly — exit code 0 (verified via wrapper capturing $?).

## Ready for manual run — 2026-12-21

Fresh binary built at `bin/extmover` (commit b775254, includes the
2026-12-21 P3 features). Run `./bin/extmover` with no arguments to start
the TUI and work through the checklist above against your real registry.
Note: the checklist expects 5 imported entries — if your registry has a
different count, verify the statuses match what `extmover list` shows.

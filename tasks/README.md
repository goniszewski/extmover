# extmover — Task Board

Kanban-style MD task tracking.

```
backlog/      — ideas, future work, not yet scheduled
todo/         — ready to pick up
in-progress/  — actively being worked on
blocked/      — waiting on something external
done/         — completed
```

File naming: `NNN-short-slug.md` (NNN = rough priority / sequence).

## Overhaul sequence

[Safe-core audit, ADR and gates](../docs/safe-core.md) are the milestone A
backlog. Until gate 3 passes on native macOS, do not claim metadata parity
or prioritize new relocation targets. After A: B scanning/presets/volume
management; C JSON/profiles and opt-in repair; D TUI/Finder/distribution;
E optional SwiftUI client. Existing task files remain as discrete checks.

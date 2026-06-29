# SwiftBar / xbar menu-bar plugin

Low-priority follow-up. Calls `extmover list --json` and renders a summary in the menu bar.

**Ideas**
- Show count of tracked entries + any OFFLINE/BROKEN entries highlighted
- Click entry → open Terminal with `extmover restore <src>`
- Refresh on disk mount/unmount (poll every 30s or use `diskutil activity`)

No code changes to extmover needed beyond ensuring `list --json` output is stable.

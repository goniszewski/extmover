# Transfer modes: plain move (no link) and tracked copy

**Backlog — future CLI features, deferred from the 2026-12-22 hardening pass**

The Transfer view once advertised "Move" (relocate without leaving a
symlink) and "Copy" (original stays in place) modes that silently
executed move-and-link (security findings 2 and 3, CWE-440). The UI now
offers only what the CLI implements (ADR-0014). Implementing the two
modes properly is a CLI feature, not a UI change:

- `move --no-link <src> --to <disk>` — relocate without leaving a
  symlink. Open design questions: is the entry registered? (The registry
  model assumes a symlink at Source; status/repair/verify all read
  through it.) What do undo/restore mean for it?
- `copy <src> --to <disk>` — verified copy that leaves the original in
  place. Open design questions: tracked as an entry or untracked? If
  tracked, what does the symlink-less status model report?

Both need an ADR covering registry semantics before any UI exposes them.
Until then the UI must not offer them (never leave silent no-ops or
confirmed-but-not-executed modes).

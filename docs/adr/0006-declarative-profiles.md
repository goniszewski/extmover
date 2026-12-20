# ADR-0006: Versioned Declarative Profiles

Date: 2026-10-09
Status: Accepted

## Context

The P1 milestone requires "versioned declarative profiles (validate, plan,
apply, export, diff) with dry-runs and portable volume mappings." Users
need to describe a set of relocations in a file that can be version-
controlled, shared across machines, and applied repeatably.

## Decision

Create an `internal/profiles` package implementing JSON-based declarative
profiles with five operations: validate, plan, apply, export, diff.

### Profile format (version 1)

```json
{
  "version": 1,
  "name": "my-dev-setup",
  "description": "Relocate dev caches to external SSD",
  "volume": { "uuid": "ABC-123" },
  "entries": [
    { "source": "~/Library/Developer/Xcode/DerivedData", "preset": "xcode-derived-data" },
    { "source": "~/.npm", "preset": "npm-cache" }
  ]
}
```

### Portable volume mappings

The `volume` field uses `VolumeRef{UUID, Name}` — never a hardcoded mount
path. At apply time, `ResolveVolume` matches against currently mounted
external volumes, preferring UUID and falling back to name. This makes
profiles portable across machines and remounts: the same profile works
whether the drive is at `/Volumes/SSD` or `/Volumes/SSD-2`.

### Operations

| Operation | Description |
|-----------|-------------|
| `validate` | Check profile correctness (version, required fields, known presets, no duplicate sources). No filesystem access. |
| `plan` | Resolve volume + expand paths. Dry-run: shows what would be moved where. No writes. |
| `apply` | Execute all moves via the mover engine. Supports `--dry-run` (delegates to plan). |
| `export` | Generate a profile from the current registry. |
| `diff` | Compare two profiles, reporting added/removed/changed entries. |

### Preset integration

Entries can reference a `preset` ID from the `internal/presets` package.
When set, the plan output includes the preset's native config hint and
warnings, guiding users toward config-based relocation over symlinks.

## Consequences

- Profiles are JSON, version-controllable, and human-readable.
- Volume portability: profiles work across machines and remounts.
- Dry-run via `plan` or `apply --dry-run` shows exactly what would happen.
- Validation catches errors before any filesystem access.
- Export enables round-tripping: registry → profile → edit → apply.
- The CLI exposes all five operations under `extmover profile <subcommand>`.

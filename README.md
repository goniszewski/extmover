# extmover

A terminal UI for moving files and directories to an external disk and replacing them with symlinks — with a persistent registry, repair tooling, and a Finder Quick Action.

Replaces the one-shot `move-and-symlink.zsh` pattern with full tracking: every moved item is recorded, disk presence is detected automatically, and restoring or repairing a broken link is a single keypress.

---

## Features

- **Move** any file or directory to an external disk; a symlink is left in its place
- **Restore** a moved item back to its original location (optionally keeping the external copy)
- **Repair** broken symlinks when a disk remounts under a different path
- **Import** pre-existing symlinks that point to an external volume into the registry
- **Doctor** — validate all tracked entries (symlink intact, target reachable, size sane)
- **Disks panel** — mounted externals with free/total space and per-disk entry counts
- **Persistent JSON registry** at `~/Library/Application Support/extmover/registry.json`
- **Finder Quick Action** — right-click any folder → *Move to External*

---

## Installation

**Requirements:** macOS, Go 1.22+

```bash
git clone https://github.com/goniszewski/extmover.git
cd extmover
make build      # → bin/extmover
make install    # → ~/bin/extmover
```

Install the Finder Quick Action (right-click integration):

```bash
extmover service install
killall Finder
```

---

## Usage

### TUI (default)

```
extmover
```

| Key | Action |
|-----|--------|
| `m` | Move a file/directory to external disk |
| `r` | Restore selected entry |
| `f` | Repair broken symlink |
| `i` | Import existing symlinks |
| `d` | Disks panel |
| `/` | Filter entries |
| `?` | Help |
| `q` | Quit |

### CLI

```bash
extmover list [--json]                  # list tracked entries
extmover move <src> [--to <disk>]       # move and symlink (used by Finder Action)
extmover restore <src> [--keep]         # restore in place
extmover repair <src>                   # re-link to current mount point
extmover import [<root>...]             # scan roots for unregistered symlinks
extmover disks [--json]                 # list mounted externals
extmover doctor                         # validate all entries
extmover recover [--json]               # inspect transaction records
extmover recover --apply <id>           # reconcile one unambiguous transaction
extmover service install|uninstall      # manage Finder Quick Action
```

---

## How it works

**Safety-core work in progress.** Use disposable test data, not your only copy
of anything important. Quit any application that writes to the source.

Move and restore copy into private staging and compare per-path SHA-256,
file types and sizes, symlink targets, mode, owner/group, modification
time, readable extended attributes and hard-link topology. They re-read
the source before committing.
The original is retained after move in a sibling `.extmover-original-…`
directory (reported by the CLI and registry); restore retains the
external copy. The `--keep` flag remains accepted for compatibility.
This branch does not yet reclaim the source's disk space automatically.
Directories left by a failed operation may contain partial or verified
copies; inspect before retrying or removing them.

On macOS this branch uses Apple's `ditto` for files and directories and
limits new moves to APFS. It refuses protected paths, selected app-managed
locations, relative links escaping the tree and conflicting destinations.
The manifest checks readable xattr bytes, but does not prove ACL, resource
fork, Finder metadata, sparse allocation or signed-app compatibility on
native macOS. A symlink is not a backup.
See [the safe-core plan](docs/safe-core.md) for what remains.

The registry stores the source path, external path, disk UUID, disk name, size, and move timestamp. Disk UUID is used by `repair` to re-link correctly when a volume remounts under a different path (e.g. macOS appends "1" to avoid name collisions).

---

## Registry location

```
~/Library/Application Support/extmover/registry.json
```

CLI and TUI move/restore operations serialize cooperating writers, sync
staging and write an operation record before exchanging paths. Registry
writes use a unique temp file, file sync, atomic rename and directory
sync. Records are under `transactions/` alongside the registry. This is
not a guarantee against drive/controller power loss.

After interruption, close the app using the files and reconnect the
expected volume at the original mount point. Run `extmover recover` to
see the transaction ID and paths. `recover --apply ID` either reconciles
a completed exchange or records that the original was not exchanged.
It never deletes copies or resumes copying automatically. If evidence
does not match, keep both copies and inspect the paths and journal before
attempting manual repair. Do not edit the registry to bypass recovery.

---

## License

MIT — see [LICENSE](LICENSE).

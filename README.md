# extmover

A terminal UI for moving files and directories to an external disk and replacing them with symlinks — with a persistent registry, repair tooling, and a Finder Quick Action.

Replaces the one-shot `move-and-symlink.zsh` pattern with full tracking: every moved item is recorded, disk presence is detected automatically, and restoring or repairing a broken link is a single keypress.

---

## Features

- **Move** any file or directory to an external disk; a symlink is left in its place
- **Restore** a moved item back to its original location (optionally keeping the external copy)
- **Repair** broken symlinks when a disk remounts under a different path
- **Import** pre-existing symlinks that point to an external volume into the registry
- **Doctor** — validate all tracked entries (symlink intact, target reachable); exits 1 when any entry needs attention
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
extmover doctor                         # validate all entries (exit 1 on issues)
extmover service install|uninstall      # manage Finder Quick Action
```

For `move`, `--to` may appear before or after the source path. The selector accepts
either the external disk's displayed name or its volume UUID:

```bash
extmover move --to mac_mini_ext ~/large-directory
extmover move ~/large-directory --to FD417272-B91F-4A56-9AA8-39F5BB8CC871
```

---

## How it works

`move` copies the source to the external disk with `rsync -aH` (directories) or `ditto` (files), verifies the size matches within 1%, renames the original to a `.pre-symlink-backup`, creates the symlink, then removes the backup. Any failure between rename and symlink creation rolls back automatically.

`restore` copies the external copy back via `rsync -aH` (directories) or `ditto` (files), verifies size, swaps the symlink for the restored directory, and (unless `--keep`) removes the external copy.

The registry stores the source path, external path, disk UUID, disk name, size, and move timestamp. Disk UUID is used by `repair` to re-link correctly when a volume remounts under a different path (e.g. macOS appends "1" to avoid name collisions).

---

## Registry location

```
~/Library/Application Support/extmover/registry.json
```

Writes are atomic (temp file + `os.Rename`).

---

## License

MIT — see [LICENSE](LICENSE).

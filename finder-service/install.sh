#!/bin/zsh
# Install the extmover Finder Quick Action.
# This is a thin wrapper around `extmover service install`.
# The actual workflow generation is done by the binary.

set -euo pipefail

BINARY="${EXTMOVER_BIN:-${HOME}/bin/extmover}"

if [[ ! -x "$BINARY" ]]; then
  print -u2 "extmover not found at $BINARY. Run 'make install' first."
  exit 1
fi

"$BINARY" service install
print "Reloading Finder services..."
/System/Library/CoreServices/pbs -flush 2>/dev/null || true
print "Done. Right-click a file or folder in Finder to see 'Move to External'."

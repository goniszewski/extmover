#!/bin/bash
# Opt-in acceptance smoke test. Never points ExtMover at an existing drive.
set -euo pipefail

if [[ $(uname -s) != Darwin ]]; then
  printf '%s\n' 'Requires native macOS; nothing was created.' >&2
  exit 2
fi
if [[ $# != 1 || ! -x "$1" ]]; then
  printf '%s\n' 'Usage: bash scripts/test-macos-volume.sh ./bin/extmover' >&2
  exit 2
fi
bin="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
tmp=$(mktemp -d)
image="$tmp/fixture.dmg"
volume_name="ExtMover-test-$(uuidgen)"
device=""
cleanup() {
  if [[ -n $device ]]; then
    hdiutil detach "$device" >/dev/null || {
      printf 'Could not detach test image %s; keeping %s\n' "$device" "$tmp" >&2
      return
    }
  fi
  chmod -RN "$tmp" 2>/dev/null || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT
export HOME="$tmp/home"
mkdir "$HOME"
hdiutil create -size 256m -fs APFS -volname "$volume_name" "$image" >/dev/null
attach_out=$(hdiutil attach -nobrowse -owners on "$image")
device=$(awk 'NR == 1 {print $1}' <<<"$attach_out")
[[ "$device" =~ ^/dev/disk[0-9]+$ ]]
volume="/Volumes/$volume_name"
[[ -d $volume ]]
src="$(cd "$tmp" && pwd -P)/sample"
dst="$volume/extmover/sample"
mkdir "$src"
printf 'sample\n' > "$src/file"
ln "$src/file" "$src/hardlink"
ln -s file "$src/relative"
xattr -w com.extmover.fixture marker "$src/file"
printf 'test fork\n' > "$src/file/..namedfork/rsrc"
chmod 640 "$src/file"
chmod +a 'everyone deny delete' "$src/file"

"$bin" move "$src" --to "$volume_name"
[[ $(readlink "$src") == "$dst" ]]
[[ $(readlink "$dst/relative") == file ]]
[[ $(stat -f %i "$dst/file") == "$(stat -f %i "$dst/hardlink")" ]]
[[ $(stat -f %Lp "$dst/file") == 640 ]]
[[ $(xattr -p com.extmover.fixture "$dst/file") == marker ]]
[[ $(cat "$dst/file/..namedfork/rsrc") == 'test fork' ]]
ls -le "$dst/file" | grep -q 'everyone deny delete'
"$bin" recover --json
"$bin" restore "$src" --keep
[[ ! -L "$src" && -f "$src/file" && -f "$dst/file" ]]
[[ $(stat -f %i "$src/file") == "$(stat -f %i "$src/hardlink")" ]]
[[ $(xattr -p com.extmover.fixture "$src/file") == marker ]]
[[ $(cat "$src/file/..namedfork/rsrc") == 'test fork' ]]
ls -le "$src/file" | grep -q 'everyone deny delete'
"$bin" recover --json
printf '%s\n' 'Native disposable APFS round trip passed for this fixture.'

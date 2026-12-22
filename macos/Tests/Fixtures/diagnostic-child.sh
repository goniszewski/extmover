#!/bin/sh
# diagnostic-child.sh — owned test fixture for DiagnosticRunnerTests.
# Never shipped, never run outside the hosted test suite: it reads no
# registry, touches nothing but the marker file the test names via its
# environment, and writes only to its own stdout/stderr. The mode rides
# in EXTMOVER_DIAGNOSTIC_CHILD_MODE so the child's argv stays exactly
# what DiagnosticRunner built: [verb, source, --json].
#
# Modes:
#   envelope-ok     valid verify envelope, exit 0
#   envelope-drift  valid verify drift envelope, exit 1 (verify's real
#                   drift exit status)
#   usage-error     message on stderr, exit 2
#   argv-echo       prints its argv one per line, exit 0 — pins the
#                   argument array and proves metacharacters stay inert
#   garbage         non-JSON bytes, exit 0 — the runner returns them
#                   verbatim and never interprets
#   chatty          interleaves 100 KiB across BOTH streams, exit 0 —
#                   a sequential drain would deadlock on a full pipe
#   oversized       keeps writing stdout until terminated
#   slow            execs a 30 s sleep (dies on TERM: deadline/cancel)
#   stubborn        records TERM in the marker and keeps sleeping until
#                   killed (grace-escalation proof; /bin/sleep is exec'd
#                   so the runner's pid stays the stubborn process)

mode=${EXTMOVER_DIAGNOSTIC_CHILD_MODE:-envelope-ok}
marker=${EXTMOVER_DIAGNOSTIC_MARKER:-}

# Every mode proves it started; a refused run must leave this absent.
[ -n "$marker" ] && printf 'start\n' >>"$marker"

case $mode in
  envelope-ok)
    printf '{"v":1,"cmd":"verify","generated_at":"2026-09-30T00:00:00Z","ok":true,"verifiable":true,"source":"%s","files_matched":3}\n' "$2"
    exit 0
    ;;
  envelope-drift)
    printf '{"v":1,"cmd":"verify","generated_at":"2026-09-30T00:00:00Z","ok":false,"verifiable":true,"source":"%s","files_matched":1,"changed":[{"path":"lake.txt","details":["lake.txt: content changed"]}]}\n' "$2"
    exit 1
    ;;
  usage-error)
    printf 'unknown diagnostic shape\n' >&2
    exit 2
    ;;
  argv-echo)
    for a in "$@"; do
      printf '%s\n' "$a"
    done
    exit 0
    ;;
  garbage)
    printf 'this is not json'
    exit 0
    ;;
  chatty)
    i=0
    while [ "$i" -lt 100 ]; do
      printf '%01024d' "$i"
      printf '%01024d' "$i" >&2
      i=$((i + 1))
    done
    exit 0
    ;;
  fast-overflow)
    printf 123456789
    exit 0
    ;;
  fast-stderr-overflow)
    printf 123456789 >&2
    exit 0
    ;;
  oversized)
    i=0
    while :; do
      printf '%01024d' "$i"
      i=$((i + 1))
    done
    ;;
  slow)
    exec /bin/sleep 30
    ;;
  stubborn)
    note_term() {
      [ -n "$marker" ] && printf 'TERM\n' >>"$marker"
    }
    trap note_term TERM
    # Background sleep + wait: a trapped TERM interrupts `wait`, runs the
    # handler and returns control here. Waiting on a foreground sleep
    # instead would defer the trap until that sleep completes (60 s), and
    # the runner's one-second KILL escalation would beat it.
    while :; do
      /bin/sleep 60 &
      wait $!
    done
    ;;
  *)
    printf 'unknown fixture mode\n' >&2
    exit 3
    ;;
esac

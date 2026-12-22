# ADR-0002: Hash Algorithm Evaluation — SHA-256 vs BLAKE3 vs Native Copy

Date: 2026-10-09
Status: Accepted

## Context

The goal requires evaluating "SHA-256 vs. BLAKE3 vs. native copy" for
integrity verification of relocated data. The manifest system
(`internal/mover/manifest.go`) currently uses SHA-256 from the Go standard
library to hash every regular file during move, restore, undo, and verify
operations.

## Evaluation

### Benchmark methodology

Benchmarks run on Apple M4 (ARM64, darwin) with
`go test -bench=BenchmarkHash -benchtime=3s`. Test data is deterministic
pseudo-random (not zeros, to avoid transparent compression skew). The
benchmark file is preserved at
`internal/mover/hash_bench_test.go` for future re-evaluation.

### Results: SHA-256 vs BLAKE3 (Apple M4, ARM64)

| Size   | SHA-256       | BLAKE3        | SHA-256 speedup |
|--------|---------------|---------------|-----------------|
| 4 KiB  | 204 MB/s      | 180 MB/s      | 1.13x           |
| 64 KiB | 1450 MB/s     | 1214 MB/s     | 1.19x           |
| 1 MiB  | 2119 MB/s     | 1806 MB/s     | 1.17x           |
| 16 MiB | 2129 MB/s     | 1741 MB/s     | 1.22x           |
| 256 MiB| 2172 MB/s     | 1716 MB/s     | 1.27x           |
| 1 GiB  | 2113 MB/s     | 1750 MB/s     | 1.21x           |

**SHA-256 is 13–27% faster than BLAKE3 across all file sizes on Apple
Silicon.** This is because ARMv8 Crypto Extensions provide hardware
SHA-256 acceleration, which the Go standard library exploits. The
zeebo/blake3 Go implementation does not have equivalent ARM64 hardware
acceleration. BLAKE3's well-known speed advantage applies to x86_64
platforms without SHA-NI, which is not the target platform for this
macOS-only utility.

### Native copy (APFS clonefile) assessment

`clonefile(2)` creates an APFS copy-on-write clone that is instantaneous
and inherently consistent — no hashing needed. However, it is **not
applicable** to extmover's core use case:

1. `clonefile` only works within the same APFS volume. Extmover's purpose
   is relocating data to *external* storage, which is a different volume
   (and may not be APFS at all — exFAT, NTFS, etc.).
2. Even on APFS-to-APFS across volumes, `clonefile` returns `EXDEV`.
3. The copy must be a real data transfer, and verification must be
   cryptographic.

Native copy is therefore rejected for the cross-volume relocation use
case. It could be an optimization for same-volume operations, but extmover
does not perform same-volume moves.

### Disk I/O is the real bottleneck

At ~2,100 MB/s, SHA-256 hashing is faster than any external drive
interface:

| Interface          | Max throughput | SHA-256 headroom |
|--------------------|----------------|------------------|
| USB 2.0            | ~40 MB/s       | 52x              |
| USB 3.0 / 3.1 Gen1 | ~400 MB/s      | 5.3x             |
| USB 3.1 Gen2       | ~900 MB/s      | 2.3x             |
| Thunderbolt 3/4    | ~2,800 MB/s    | 0.75x (saturation)|

For all but the fastest Thunderbolt drives, the disk I/O — not the hash
algorithm — determines verification speed. The hash algorithm choice has
negligible real-world impact.

## Decision

**Keep SHA-256 from the Go standard library.** Rationale:

1. **Faster on the target platform.** Hardware-accelerated on Apple
   Silicon, which is the only platform extmover supports.
2. **Zero dependencies.** `crypto/sha256` is in the standard library.
   BLAKE3 would add `github.com/zeebo/blake3` as a dependency for no
   benefit.
3. **Cryptographically sound.** SHA-256 remains secure against all
   practical attacks. The threat model is accidental corruption during
   copy, not adversarial collision — even MD5 would suffice for that, but
   SHA-256 costs nothing extra on Apple Silicon.
4. **Disk I/O is the bottleneck.** For external drives, hashing at
   2,100 MB/s is never the limiting factor.

BLAKE3 is not adopted. The benchmark file is retained so this decision
can be re-evaluated if the platform or threat model changes.

## Consequences

- `github.com/zeebo/blake3` is removed from `go.mod` (it was added only
  for this evaluation).
- The benchmark file `internal/mover/hash_bench_test.go` is retained but
  the BLAKE3 benchmark functions are build-tagged or removed since the
  dependency is gone. The SHA-256 benchmark remains for regression
  tracking.
- No code changes to the manifest system.

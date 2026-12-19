package mover

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Hash algorithm benchmarks. See docs/adr/0002-hash-algorithm-evaluation.md
// for the full evaluation that compared SHA-256 against BLAKE3 and native
// copy (APFS clonefile). The conclusion: SHA-256 from the standard library
// is retained because it is hardware-accelerated on Apple Silicon
// (13-27% faster than the zeebo/blake3 Go implementation across all file
// sizes), has zero dependencies, and disk I/O — not hashing — is the
// bottleneck for external drives.
//
// These benchmarks are retained for regression tracking. If the platform
// or threat model changes, re-evaluate per the ADR.
//
// Run: go test -bench=BenchmarkHashSHA256 -benchtime=3s -run=^$ ./internal/mover/

func benchmarkFile(b *testing.B, size int64) string {
	b.Helper()
	dir := b.TempDir()
	path := filepath.Join(dir, "bench.bin")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	// Write deterministic pseudo-random data (not all zeros, which some
	// filesystems compress transparently and would skew results).
	chunk := make([]byte, 1<<20) // 1 MiB
	for i := range chunk {
		chunk[i] = byte(i*31 + 7)
	}
	remaining := size
	for remaining > 0 {
		n := int64(len(chunk))
		if remaining < n {
			n = remaining
		}
		if _, err := f.Write(chunk[:n]); err != nil {
			f.Close()
			b.Fatal(err)
		}
		remaining -= n
	}
	f.Close()
	return path
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var benchSizes = []struct {
	name string
	size int64
}{
	{"4KiB", 4 << 10},
	{"64KiB", 64 << 10},
	{"1MiB", 1 << 20},
	{"16MiB", 16 << 20},
	{"256MiB", 256 << 20},
	{"1GiB", 1 << 30},
}

func BenchmarkHashSHA256(b *testing.B) {
	for _, s := range benchSizes {
		b.Run(s.name, func(b *testing.B) {
			path := benchmarkFile(b, s.size)
			b.SetBytes(s.size)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := hashFileSHA256(path); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

//go:build !darwin

package mover

// xattrMap is unsupported off macOS: extended attributes are omitted from
// manifests and therefore not fidelity-checked on this platform. Content,
// size, mode, kind, and symlink targets are still verified everywhere.
func xattrMap(path string) (map[string]string, error) {
	return nil, nil
}

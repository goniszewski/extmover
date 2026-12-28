package registry

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The substitution tests pin the transaction boundary against path
// substitution: the registry path or its parent turning into a symlink (or
// otherwise changing identity) between validation and replacement must be
// refused before anything is written, leaving the substituted path, the
// sentinel behind it, and the previous registry byte-for-byte untouched.

// victimFile seeds a sentinel registry file outside the registry root; its
// bytes must survive every refused transaction unchanged.
func victimFile(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "victim.json")
	writeRegFile(t, path, freshReg(seedEntry("/victim")))
	return path
}

func readFileBytes(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// mustBeSymlink asserts that path is still a symlink with exactly the given
// target: a refused transaction must not replace the planted path.
func mustBeSymlink(t *testing.T, path, target string) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink (mode %v)", path, fi.Mode())
	}
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Fatalf("symlink target = %q (%v), want %q", got, err, target)
	}
}

// armRenameWitness wraps seamRename so the test can assert the rename never
// ran: the refusal must happen before the replacement, not after it.
func armRenameWitness(t *testing.T) *bool {
	t.Helper()
	called := false
	orig := seamRename
	swapSeam(t, &seamRename, func(oldname, newname string) error {
		called = true
		return orig(oldname, newname)
	})
	return &called
}

// TestMutateAcceptsNormalRegistryLayout is the positive control: a plain
// registry root with a normal file keeps completing create, update, and
// load, and the JSON bytes and 0600 mode contract are unchanged.
func TestMutateAcceptsNormalRegistryLayout(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	want := readFileBytes(t, regPath)

	if _, err := mutatePath(regPath, func(*Registry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := readFileBytes(t, regPath); got != want {
		t.Error("no-op mutate changed the persisted JSON bytes")
	}
	if fi, err := os.Stat(regPath); err != nil {
		t.Fatal(err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %04o, want 0600", fi.Mode().Perm())
	}

	// create on a fresh root, then load back
	created := filepath.Join(dir, "fresh", "registry.json")
	if _, err := mutatePath(created, func(r *Registry) error {
		r.AddIfNew(seedEntry("/new"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	onDisk := readReg(t, created)
	if onDisk.Version != currentVersion || len(onDisk.Entries) != 1 {
		t.Fatalf("unexpected persisted state: version=%d entries=%d", onDisk.Version, len(onDisk.Entries))
	}
	if fi, err := os.Stat(created); err != nil {
		t.Fatal(err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("created mode = %04o, want 0600", fi.Mode().Perm())
	}
}

// TestMutateRefusesRegistryPathSymlink: the registry path itself is a
// symlink to a file outside the registry root. The transaction must be
// refused with the symlink and the sentinel behind it left exactly as found,
// and no staging file created.
func TestMutateRefusesRegistryPathSymlink(t *testing.T) {
	outside := t.TempDir()
	sentinel := victimFile(t, outside)
	sentinelBytes := readFileBytes(t, sentinel)

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	if err := os.Symlink(sentinel, regPath); err != nil {
		t.Fatal(err)
	}

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/attacker"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath accepted a symlinked registry path")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	mustBeSymlink(t, regPath, sentinel)
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel behind the registry symlink was modified")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left behind", n)
	}
}

// TestMutateRefusesParentDirectorySymlink: the registry's parent directory
// is a symlink into another tree. Nothing may be written through it: the
// sentinel registry in the linked tree stays byte-for-byte intact and no
// lock or staging file appears there.
func TestMutateRefusesParentDirectorySymlink(t *testing.T) {
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "registry.json")
	writeRegFile(t, sentinel, freshReg(seedEntry("/victim")))
	sentinelBytes := readFileBytes(t, sentinel)

	dir := t.TempDir()
	link := filepath.Join(dir, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	regPath := filepath.Join(link, "registry.json")

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/attacker"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath accepted a symlinked registry parent")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel registry in the linked tree was overwritten")
	}
	for _, pattern := range []string{"registry.json.tmp-*", "registry.json.lock"} {
		matches, _ := filepath.Glob(filepath.Join(outside, pattern))
		if len(matches) != 0 {
			t.Errorf("refused transaction left %v in the linked tree", matches)
		}
	}
}

// TestMutateRefusesParentBecomingSymlinkDuringMutation: the parent is
// swapped for a symlink while the mutator runs, before the save opens the
// directory. The open without following a final symlink must refuse before
// any staging file is created and before anything is written through the
// substituted path.
func TestMutateRefusesParentBecomingSymlinkDuringMutation(t *testing.T) {
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "registry.json")
	writeRegFile(t, sentinel, freshReg(seedEntry("/victim")))
	sentinelBytes := readFileBytes(t, sentinel)

	root := t.TempDir()
	dir := filepath.Join(root, "regdir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	_, err := mutatePath(regPath, func(r *Registry) error {
		if err := os.Rename(dir, dir+".real"); err != nil {
			t.Fatal(err)
		}
		return os.Symlink(outside, dir)
	})
	if err == nil {
		t.Fatal("mutatePath wrote through a parent swapped to a symlink mid-transaction")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel overwritten after the parent became a symlink")
	}
	matches, _ := filepath.Glob(filepath.Join(outside, tempPrefix+"*"))
	if len(matches) != 0 {
		t.Errorf("staging files left in the substituted directory: %v", matches)
	}
}

// TestMutateRefusesEntryBecomingSymlinkDuringMutation: the registry entry
// is swapped for a symlink while the mutator runs. The refusal must precede
// staging: no temp file is created, the symlink is not replaced, and the
// sentinel stays intact.
func TestMutateRefusesEntryBecomingSymlinkDuringMutation(t *testing.T) {
	outside := t.TempDir()
	sentinel := victimFile(t, outside)
	sentinelBytes := readFileBytes(t, sentinel)

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	_, err := mutatePath(regPath, func(r *Registry) error {
		if err := os.Remove(regPath); err != nil {
			t.Fatal(err)
		}
		return os.Symlink(sentinel, regPath)
	})
	if err == nil {
		t.Fatal("mutatePath accepted an entry swapped to a symlink mid-transaction")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	mustBeSymlink(t, regPath, sentinel)
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel behind the mid-transaction symlink was modified")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left behind", n)
	}
}

// TestMutateRefusesSwapToSymlinkBeforeRename: the validated registry file is
// swapped for a symlink after validation but before the rename. The rename
// must be refused (never run), the planted symlink must survive, and the
// sentinel behind it must keep its bytes.
func TestMutateRefusesSwapToSymlinkBeforeRename(t *testing.T) {
	outside := t.TempDir()
	sentinel := victimFile(t, outside)
	sentinelBytes := readFileBytes(t, sentinel)

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	stash := filepath.Join(dir, "registry.real")

	called := armRenameWitness(t)
	swapSeam(t, &seamSyncFile, func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		// attacker: swap the validated file for a symlink to the sentinel
		// after validation, right before the rename
		if err := os.Rename(regPath, stash); err != nil {
			return err
		}
		return os.Symlink(sentinel, regPath)
	})

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath renamed over a path swapped to a symlink before the rename")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if *called {
		t.Error("rename ran despite the substitution")
	}
	mustBeSymlink(t, regPath, sentinel)
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel behind the swapped-in symlink was modified")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left behind", n)
	}
}

// TestMutateRefusesParentSwapBeforeRename: the parent directory is swapped
// for a symlink after validation but before the rename. The rename must be
// refused, the sentinel in the substituted tree must keep its bytes, and the
// staging file must be removed even though its directory was renamed away.
func TestMutateRefusesParentSwapBeforeRename(t *testing.T) {
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "registry.json")
	writeRegFile(t, sentinel, freshReg(seedEntry("/victim")))
	sentinelBytes := readFileBytes(t, sentinel)

	root := t.TempDir()
	dir := filepath.Join(root, "regdir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	called := armRenameWitness(t)
	swapSeam(t, &seamSyncFile, func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		// attacker: swap the parent for a symlink into the victim tree
		if err := os.Rename(dir, dir+".real"); err != nil {
			return err
		}
		return os.Symlink(outside, dir)
	})

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath renamed through a parent swapped mid-transaction")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if *called {
		t.Error("rename ran despite the parent substitution")
	}
	if got := readFileBytes(t, sentinel); got != sentinelBytes {
		t.Error("sentinel in the substituted directory was overwritten")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left in the substituted directory", n)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir+".real", tempPrefix+"*")); len(matches) != 0 {
		t.Errorf("staging files left in the renamed-away directory: %v", matches)
	}
}

// TestMutateRefusesDestinationReplacedBeforeRename: a different regular file
// is swapped in over the validated path after validation. The rename must be
// refused even though nothing is a symlink: the destination's identity
// changed.
func TestMutateRefusesDestinationReplacedBeforeRename(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	planted := filepath.Join(dir, "planted.json")
	writeRegFile(t, planted, freshReg(seedEntry("/planted")))
	plantedBytes := readFileBytes(t, planted)

	called := armRenameWitness(t)
	swapSeam(t, &seamSyncFile, func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		return os.Rename(planted, regPath)
	})

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath renamed over a replaced destination")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if *called {
		t.Error("rename ran despite the identity change")
	}
	if got := readFileBytes(t, regPath); got != plantedBytes {
		t.Error("the swapped-in file was overwritten")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left behind", n)
	}
}

// TestMutateRefusesDestinationAppearingBeforeRename: a path expected to be
// created (absent at validation) appears before the rename. The create must
// be refused and the planted file left untouched.
func TestMutateRefusesDestinationAppearingBeforeRename(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	planted := filepath.Join(dir, "planted.json")
	writeRegFile(t, planted, freshReg(seedEntry("/planted")))
	plantedBytes := readFileBytes(t, planted)

	called := armRenameWitness(t)
	swapSeam(t, &seamSyncFile, func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		return os.Rename(planted, regPath)
	})

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/new"))
		return nil
	})
	if err == nil {
		t.Fatal("mutatePath renamed over a file that appeared at the create target")
	}
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if *called {
		t.Error("rename ran despite the appeared destination")
	}
	if got := readFileBytes(t, regPath); got != plantedBytes {
		t.Error("the planted file was overwritten")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d staging files left behind", n)
	}
}

// TestMutateRefusesLockSidecarSymlink pins the lock-sidecar substitution
// refusal: a pre-planted symlinked registry.json.lock must not redirect
// the flock onto an arbitrary file — previously the sidecar was opened
// without O_NOFOLLOW (the journal sidecar got the hardening first).
func TestMutateRefusesLockSidecarSymlink(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("sentinel\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/original")))
	before := readFileBytes(t, regPath)
	if err := os.Symlink(victim, regPath+".lock"); err != nil {
		t.Fatal(err)
	}

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/attacker"))
		return nil
	})
	if !errors.Is(err, ErrPathSubstituted) {
		t.Fatalf("err = %v, want a %v", err, ErrPathSubstituted)
	}
	if got := readFileBytes(t, victim); got != "sentinel\n" {
		t.Error("lock symlink target was modified")
	}
	if got := readFileBytes(t, regPath); got != before {
		t.Error("registry modified despite the lock refusal")
	}
	mustBeSymlink(t, regPath+".lock", victim)
}

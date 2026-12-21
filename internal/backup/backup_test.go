package backup

import (
	"errors"
	"strings"
	"testing"
)

func TestDetectTimeMachineCache(t *testing.T) {
	InvalidateCache()
	callCount := 0
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		callCount++
		return "Time Machine configured", nil
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	// First call should invoke tmutil.
	DetectTimeMachine()
	firstCount := callCount

	// Second call within TTL should use cache.
	DetectTimeMachine()
	if callCount != firstCount {
		t.Errorf("cache miss: callCount = %d, want %d (cached)", callCount, firstCount)
	}

	// After invalidation, should invoke tmutil again.
	InvalidateCache()
	DetectTimeMachine()
	if callCount <= firstCount {
		t.Error("cache invalidation failed: tmutil not called again")
	}
}

func TestDetectTimeMachineNotConfigured(t *testing.T) {
	InvalidateCache()
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		return "", errors.New("tmutil not available")
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	status := DetectTimeMachine()
	if status.Enabled {
		t.Error("should not be enabled when tmutil fails")
	}
	if status.Error == "" {
		t.Error("should have error set")
	}
}

func TestDetectTimeMachineNoDestinations(t *testing.T) {
	InvalidateCache()
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		if args[0] == "info" {
			return "No destinations configured", nil
		}
		return "", nil
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	status := DetectTimeMachine()
	if status.Enabled {
		t.Error("should not be enabled with no destinations")
	}
}

func TestDetectTimeMachineConfigured(t *testing.T) {
	InvalidateCache()
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		switch args[0] {
		case "info":
			return "Time Machine configured", nil
		case "destinationinfo":
			return "Name      : Backup Drive\nURL       : /Volumes/Backup\n", nil
		case "isexcluded":
			return "[Included]  /Volumes", nil
		}
		return "", nil
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	status := DetectTimeMachine()
	if !status.Enabled {
		t.Error("should be enabled")
	}
	if len(status.Destinations) == 0 {
		t.Error("should have destinations")
	}
}

func TestCheckEntryWarningsTimeMachineDisabled(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		return false, nil
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	status := TimeMachineStatus{Enabled: false}
	warnings := CheckEntryWarnings("/Users/test/.npm", "/Volumes/Ext/.npm", status)

	// Should have: symlink-is-not-backup info + TM-not-configured warning.
	if len(warnings) < 2 {
		t.Fatalf("expected at least 2 warnings, got %d: %v", len(warnings), warnings)
	}

	found := false
	for _, w := range warnings {
		if strings.Contains(w.Reason, "not configured") && w.Severity == "warning" {
			found = true
		}
	}
	if !found {
		t.Error("should warn that Time Machine is not configured")
	}
}

func TestCheckEntryWarningsExternalExcluded(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		if strings.HasPrefix(path, "/Volumes/") {
			return true, nil // external is excluded
		}
		return false, nil
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	status := TimeMachineStatus{Enabled: true}
	warnings := CheckEntryWarnings("/Users/test/.npm", "/Volumes/Ext/.npm", status)

	found := false
	for _, w := range warnings {
		if strings.Contains(w.Reason, "excluded") && w.Severity == "warning" {
			found = true
		}
	}
	if !found {
		t.Errorf("should warn about excluded external path: %v", warnings)
	}
}

func TestCheckEntryWarningsVolumeRootExcluded(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		if path == "/Volumes/Ext" {
			return true, nil // volume root is excluded
		}
		return false, nil
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	status := TimeMachineStatus{Enabled: true}
	warnings := CheckEntryWarnings("/Users/test/.npm", "/Volumes/Ext/data/.npm", status)

	found := false
	for _, w := range warnings {
		if strings.Contains(w.Reason, "volume") && strings.Contains(w.Reason, "excluded") {
			found = true
		}
	}
	if !found {
		t.Errorf("should warn about excluded volume root: %v", warnings)
	}
}

func TestCheckEntryWarningsProtected(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		return false, nil // nothing excluded
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	status := TimeMachineStatus{Enabled: true}
	warnings := CheckEntryWarnings("/Users/test/.npm", "/Volumes/Ext/.npm", status)

	// Should have: symlink-is-not-backup info + ensure-external-backed-up info.
	// Should NOT have any warning-severity messages.
	for _, w := range warnings {
		if w.Severity == "warning" {
			t.Errorf("unexpected warning severity for protected path: %v", w)
		}
	}

	// Should always have the "symlink is not a backup" info.
	found := false
	for _, w := range warnings {
		if strings.Contains(w.Reason, "not a backup") {
			found = true
		}
	}
	if !found {
		t.Error("should always inform that symlink is not a backup")
	}
}

func TestCheckEntryWarningsAlwaysInformsSymlinkNotBackup(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		return false, nil
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	for _, enabled := range []bool{true, false} {
		status := TimeMachineStatus{Enabled: enabled}
		warnings := CheckEntryWarnings("/src", "/Volumes/Ext/dst", status)
		found := false
		for _, w := range warnings {
			if strings.Contains(w.Reason, "symlink") && strings.Contains(w.Reason, "not a backup") {
				found = true
			}
		}
		if !found {
			t.Errorf("enabled=%v: should always inform symlink is not a backup", enabled)
		}
	}
}

func TestVolumeRoot(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/Volumes/Ext/data/file", "/Volumes/Ext"},
		{"/Volumes/Ext", "/Volumes/Ext"},
		{"/Users/test/file", ""},
		{"/Volumes/", ""},
		{"/Volumes", ""},
		{"", ""},
	}
	for _, tt := range tests {
		got := volumeRoot(tt.path)
		if got != tt.want {
			t.Errorf("volumeRoot(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestEnsureNotExcluded(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		return path == "/Volumes/Excluded", nil
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	// Excluded path.
	msg, warned := EnsureNotExcluded("/Volumes/Excluded")
	if !warned {
		t.Error("should warn for excluded path")
	}
	if !strings.Contains(msg, "removeexclusion") {
		t.Errorf("warning should include removal command: %q", msg)
	}

	// Included path.
	_, warned = EnsureNotExcluded("/Volumes/Included")
	if warned {
		t.Error("should not warn for included path")
	}
}

func TestExclusionAdvice(t *testing.T) {
	advice := ExclusionAdvice()
	for _, want := range []string{"symlink", "NOT a backup", "Time Machine", "tmutil"} {
		if !strings.Contains(advice, want) {
			t.Errorf("advice missing %q", want)
		}
	}
}

func TestIsPathExcluded(t *testing.T) {
	prev := seamIsExcluded
	seamIsExcluded = func(path string) (bool, error) {
		if path == "/excluded" {
			return true, nil
		}
		return false, errors.New("tmutil error")
	}
	t.Cleanup(func() { seamIsExcluded = prev })

	excluded, err := IsPathExcluded("/excluded")
	if err != nil || !excluded {
		t.Errorf("IsPathExcluded(/excluded) = %v, %v; want true, nil", excluded, err)
	}

	_, err = IsPathExcluded("/other")
	if err == nil {
		t.Error("expected error for failing path")
	}
}

func TestIsPathExcludedCache(t *testing.T) {
	InvalidateCache()
	calls := map[string]int{}
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		calls[args[1]]++
		if args[1] == "/Volumes/Ext/excluded" {
			return "[Excluded]  /Volumes/Ext/excluded", nil
		}
		return "[Included]  " + args[1], nil
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	// First call per path invokes tmutil; a repeat within the TTL is cached.
	if excluded, err := IsPathExcluded("/Volumes/Ext/excluded"); err != nil || !excluded {
		t.Fatalf("IsPathExcluded = %v, %v; want true, nil", excluded, err)
	}
	if excluded, err := IsPathExcluded("/Volumes/Ext/excluded"); err != nil || !excluded {
		t.Fatalf("cached IsPathExcluded = %v, %v; want true, nil", excluded, err)
	}
	if calls["/Volumes/Ext/excluded"] != 1 {
		t.Errorf("tmutil called %d times for one path, want 1 (cached)", calls["/Volumes/Ext/excluded"])
	}

	// A different path is a separate cache entry.
	if excluded, err := IsPathExcluded("/Volumes/Ext/included"); err != nil || excluded {
		t.Fatalf("IsPathExcluded = %v, %v; want false, nil", excluded, err)
	}
	if calls["/Volumes/Ext/included"] != 1 {
		t.Errorf("tmutil called %d times for the second path, want 1", calls["/Volumes/Ext/included"])
	}

	// Invalidation forces a fresh query.
	InvalidateCache()
	if _, err := IsPathExcluded("/Volumes/Ext/excluded"); err != nil {
		t.Fatal(err)
	}
	if calls["/Volumes/Ext/excluded"] != 2 {
		t.Errorf("tmutil called %d times after invalidation, want 2", calls["/Volumes/Ext/excluded"])
	}
}

func TestIsPathExcludedErrorsNotCached(t *testing.T) {
	InvalidateCache()
	callCount := 0
	prev := seamTmutil
	seamTmutil = func(args ...string) (string, error) {
		callCount++
		if callCount == 1 {
			return "", errors.New("transient tmutil failure")
		}
		return "[Included]  /Volumes/Ext/data", nil
	}
	t.Cleanup(func() { seamTmutil = prev; InvalidateCache() })

	if _, err := IsPathExcluded("/Volumes/Ext/data"); err == nil {
		t.Fatal("first call should surface the tmutil error")
	}
	if excluded, err := IsPathExcluded("/Volumes/Ext/data"); err != nil || excluded {
		t.Fatalf("retry after error = %v, %v; want false, nil (errors are not cached)", excluded, err)
	}
	if callCount != 2 {
		t.Errorf("tmutil called %d times, want 2 (error must not be cached)", callCount)
	}
}

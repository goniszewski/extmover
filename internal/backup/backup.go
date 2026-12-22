// Package backup provides Time Machine and backup-safety awareness for
// extmover. Its core principle: a symlink is not a backup. When data is
// relocated to an external drive, Time Machine backing up the internal
// drive captures only the symlink — not the data. If the external drive
// is not itself backed up, the data has no backup at all.
//
// This package detects Time Machine configuration and generates warnings
// when relocated data may be unprotected. It never modifies Time Machine
// settings; it only informs.
package backup

import (
	"os/exec"
	"strings"
	"sync"
	"time"
)

// tmutilCacheTTL is how long Time Machine status is cached before
// re-querying tmutil. Time Machine configuration changes infrequently,
// so a 30-second cache eliminates redundant subprocess calls during
// rapid plan operations.
const tmutilCacheTTL = 30 * time.Second

// tmStatusCache caches the Time Machine status to avoid repeated tmutil
// subprocess calls. Protected by mu.
var tmStatusCache struct {
	mu     sync.Mutex
	status TimeMachineStatus
	at     time.Time
}

// exclusionCacheEntry is one cached tmutil isexcluded result for a path.
type exclusionCacheEntry struct {
	excluded bool
	at       time.Time
}

// exclusionCache caches per-path tmutil isexcluded results for
// tmutilCacheTTL. Plan operations re-check the same external path and
// volume root repeatedly, and each uncached check is a subprocess call,
// so this is the dominant plan-latency cost after the status cache.
// Protected by mu.
var exclusionCache struct {
	mu      sync.Mutex
	entries map[string]exclusionCacheEntry
}

// Warning describes a backup-safety concern for a relocated entry.
type Warning struct {
	// Source is the original location (now a symlink).
	Source string `json:"source"`
	// ExternalPath is where the data actually lives.
	ExternalPath string `json:"external_path"`
	// Reason explains the backup risk.
	Reason string `json:"reason"`
	// Severity is "warning" or "info".
	Severity string `json:"severity"`
}

// TimeMachineStatus describes the system's Time Machine configuration.
type TimeMachineStatus struct {
	// Enabled indicates whether Time Machine is configured.
	Enabled bool `json:"enabled"`
	// Destinations lists configured backup destinations.
	Destinations []string `json:"destinations,omitempty"`
	// ExternalExcluded indicates whether external volumes are excluded
	// from Time Machine backups.
	ExternalExcluded bool `json:"external_excluded"`
	// Error holds any detection error.
	Error string `json:"error,omitempty"`
}

// seamTmutil is a package-level seam so tests can inject tmutil output.
var seamTmutil = func(args ...string) (string, error) {
	cmd := exec.Command("tmutil", args...)
	out, err := cmd.Output()
	return string(out), err
}

// DetectTimeMachine probes the system's Time Machine configuration using
// tmutil. Results are cached for tmutilCacheTTL to avoid redundant
// subprocess calls. Returns a status with Enabled=false if tmutil is
// unavailable or Time Machine is not configured.
func DetectTimeMachine() TimeMachineStatus {
	tmStatusCache.mu.Lock()
	defer tmStatusCache.mu.Unlock()

	// Return cached status if still fresh.
	if time.Since(tmStatusCache.at) < tmutilCacheTTL {
		return tmStatusCache.status
	}

	status := detectTimeMachineUncached()
	tmStatusCache.status = status
	tmStatusCache.at = time.Now()
	return status
}

// detectTimeMachineUncached performs the actual tmutil queries without
// caching. Separated for testability.
func detectTimeMachineUncached() TimeMachineStatus {
	status := TimeMachineStatus{}
	// Check if Time Machine is enabled.
	out, err := seamTmutil("info")
	if err != nil {
		status.Error = err.Error()
		return status
	}

	// tmutil info exits non-zero when TM is not configured.
	// When configured, output includes destination info.
	if strings.Contains(out, "No destinations configured") || strings.TrimSpace(out) == "" {
		return status
	}

	status.Enabled = true

	// Parse destinations from tmutil destinationinfo.
	destOut, err := seamTmutil("destinationinfo")
	if err == nil {
		for _, line := range strings.Split(destOut, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "Name") || strings.HasPrefix(line, "URL") {
				// Extract the destination name/URL.
				if idx := strings.Index(line, ":"); idx >= 0 {
					val := strings.TrimSpace(line[idx+1:])
					if val != "" && val != "(null)" {
						status.Destinations = append(status.Destinations, val)
					}
				}
			}
		}
	}

	// Check if external volumes are excluded via tmutil isexcluded.
	// We check a well-known external mount point pattern.
	status.ExternalExcluded = checkExternalExcluded()

	return status
}

// checkExternalExcluded probes whether /Volumes is excluded from Time
// Machine. This is a heuristic: if /Volumes itself is excluded, all
// external drives are excluded.
func checkExternalExcluded() bool {
	out, err := seamTmutil("isexcluded", "/Volumes")
	if err != nil {
		return false
	}
	// tmutil isexcluded prints "[Excluded]  /Volumes" or "[Included]  /Volumes".
	return strings.Contains(out, "[Excluded]")
}

// seamIsExcluded is a seam for testing path exclusion checks. The default
// implementation caches per-path results for tmutilCacheTTL; tests that
// replace the seam bypass the cache entirely, and tests that replace
// seamTmutil underneath it must call InvalidateCache between scenarios.
var seamIsExcluded = func(path string) (excluded bool, err error) {
	exclusionCache.mu.Lock()
	defer exclusionCache.mu.Unlock()
	if e, ok := exclusionCache.entries[path]; ok && time.Since(e.at) < tmutilCacheTTL {
		return e.excluded, nil
	}
	out, err := seamTmutil("isexcluded", path)
	if err != nil {
		return false, err // errors are not cached: a transient tmutil
		// failure must not stick for the whole TTL
	}
	excluded = strings.Contains(out, "[Excluded]")
	if exclusionCache.entries == nil {
		exclusionCache.entries = map[string]exclusionCacheEntry{}
	}
	exclusionCache.entries[path] = exclusionCacheEntry{excluded: excluded, at: time.Now()}
	return excluded, nil
}

// CheckEntryWarnings generates backup-safety warnings for a relocated
// entry. It checks whether the external path is covered by Time Machine
// and whether the source symlink might give false confidence.
func CheckEntryWarnings(source, externalPath string, tmStatus TimeMachineStatus) []Warning {
	var warnings []Warning

	// Always inform: a symlink is not a backup.
	warnings = append(warnings, Warning{
		Source:       source,
		ExternalPath: externalPath,
		Reason:       "The symlink at the source is not a backup. Time Machine backs up the symlink, not the data on the external drive.",
		Severity:     "info",
	})

	if !tmStatus.Enabled {
		warnings = append(warnings, Warning{
			Source:       source,
			ExternalPath: externalPath,
			Reason:       "Time Machine is not configured. The data on the external drive has no backup.",
			Severity:     "warning",
		})
		return warnings
	}

	// Check if the external path is excluded from Time Machine.
	excluded, err := seamIsExcluded(externalPath)
	if err == nil && excluded {
		warnings = append(warnings, Warning{
			Source:       source,
			ExternalPath: externalPath,
			Reason:       "The external path is excluded from Time Machine. The data has no backup.",
			Severity:     "warning",
		})
		return warnings
	}

	// Check if the external volume root is excluded.
	volRoot := volumeRoot(externalPath)
	if volRoot != "" {
		excluded, err := seamIsExcluded(volRoot)
		if err == nil && excluded {
			warnings = append(warnings, Warning{
				Source:       source,
				ExternalPath: externalPath,
				Reason:       "The external volume " + volRoot + " is excluded from Time Machine. The data has no backup.",
				Severity:     "warning",
			})
			return warnings
		}
	}

	// If TM is enabled and the external path is not excluded, inform that
	// the external drive should be designated as a backup destination or
	// included in backups.
	warnings = append(warnings, Warning{
		Source:       source,
		ExternalPath: externalPath,
		Reason:       "Ensure the external drive is included in Time Machine backups or backed up by another solution. The internal drive backup only captures the symlink.",
		Severity:     "info",
	})

	return warnings
}

// volumeRoot returns the /Volumes/<name> prefix of a path, or "".
func volumeRoot(path string) string {
	if !strings.HasPrefix(path, "/Volumes/") {
		return ""
	}
	rest := path[len("/Volumes/"):]
	if rest == "" {
		return ""
	}
	parts := strings.SplitN(rest, "/", 2)
	if parts[0] == "" {
		return ""
	}
	return "/Volumes/" + parts[0]
}

// ExclusionAdvice returns human-readable advice for ensuring relocated
// data is backed up.
func ExclusionAdvice() string {
	return `Backup safety for relocated data:

1. A symlink is NOT a backup. Time Machine backs up the symlink on your
   internal drive, not the data on the external drive.

2. Ensure the external drive is backed up:
   - Add it as a Time Machine destination, OR
   - Include it in another backup solution (e.g., Carbon Copy Cloner,
     restic, rsync to another drive).

3. Verify your backup includes the external drive:
   Run: tmutil isexcluded /Volumes/YourExternalDrive
   If it prints [Excluded], remove the exclusion:
   Run: sudo tmutil removeexclusion /Volumes/YourExternalDrive

4. Test your backup restoration before relying on it.`
}

// IsPathExcluded checks whether a specific path is excluded from Time
// Machine. Returns (excluded, error).
func IsPathExcluded(path string) (bool, error) {
	return seamIsExcluded(path)
}

// EnsureNotExcluded warns if a path is excluded from Time Machine.
// It does not modify any settings.
func EnsureNotExcluded(path string) (string, bool) {
	excluded, err := seamIsExcluded(path)
	if err != nil {
		return "", false
	}
	if excluded {
		return path + " is excluded from Time Machine. Run: sudo tmutil removeexclusion " + path, true
	}
	return "", false
}

// InvalidateCache clears the cached Time Machine status and the per-path
// exclusion cache. Used by tests to ensure fresh detection after changing
// seamTmutil.
func InvalidateCache() {
	tmStatusCache.mu.Lock()
	tmStatusCache.at = time.Time{}
	tmStatusCache.mu.Unlock()
	exclusionCache.mu.Lock()
	exclusionCache.entries = nil
	exclusionCache.mu.Unlock()
}

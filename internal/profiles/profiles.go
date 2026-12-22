// Package profiles implements versioned declarative profiles for extmover.
// A profile is a JSON document describing a set of relocations to perform,
// using portable volume identifiers (UUID or name) instead of hardcoded
// mount paths. Profiles support validate, plan, apply, export, and diff
// operations with dry-run support.
//
// Profile format (version 1):
//
//	{
//	  "version": 1,
//	  "name": "my-dev-setup",
//	  "description": "Relocate dev caches to external SSD",
//	  "volume": { "uuid": "ABC-123" },  // or { "name": "External SSD" }
//	  "entries": [
//	    { "source": "~/Library/Developer/Xcode/DerivedData", "preset": "xcode-derived-data" },
//	    { "source": "~/.npm", "preset": "npm-cache" }
//	  ]
//	}
//
// The volume is resolved at apply time by matching UUID first, then name,
// against currently mounted external volumes. This makes profiles portable
// across machines and remounts.
package profiles

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"extmover/internal/disks"
	"extmover/internal/presets"
)

// CurrentVersion is the profile format version this package reads/writes.
const CurrentVersion = 1

// VolumeRef identifies a destination volume portably. UUID is preferred;
// Name is the fallback. At least one must be set.
type VolumeRef struct {
	UUID string `json:"uuid,omitempty"`
	Name string `json:"name,omitempty"`
}

// Entry describes one relocation within a profile.
type Entry struct {
	// Source is the path to relocate. Supports ~ expansion.
	Source string `json:"source"`
	// Preset, when set, links this entry to a known preset for
	// validation and native-config hints.
	Preset string `json:"preset,omitempty"`
	// Destination is an optional explicit destination path. When empty,
	// the destination is derived from the volume mount point and the
	// source's base name.
	Destination string `json:"destination,omitempty"`
}

// Profile is a versioned declarative relocation plan.
type Profile struct {
	Version     int       `json:"version"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Volume      VolumeRef `json:"volume"`
	Entries     []Entry   `json:"entries"`
}

// ValidationError describes a profile validation failure.
type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("profile %s: %s", e.Field, e.Message)
}

// Validate checks a profile for correctness without resolving volumes
// or touching the filesystem. Returns all validation errors found.
func Validate(p *Profile) []ValidationError {
	var errs []ValidationError

	if p.Version != CurrentVersion {
		errs = append(errs, ValidationError{
			Field:   "version",
			Message: fmt.Sprintf("unsupported version %d (expected %d)", p.Version, CurrentVersion),
		})
	}
	if p.Name == "" {
		errs = append(errs, ValidationError{Field: "name", Message: "name is required"})
	}
	if p.Volume.UUID == "" && p.Volume.Name == "" {
		errs = append(errs, ValidationError{
			Field:   "volume",
			Message: "volume.uuid or volume.name is required",
		})
	}
	if len(p.Entries) == 0 {
		errs = append(errs, ValidationError{Field: "entries", Message: "at least one entry is required"})
	}

	seenSources := make(map[string]bool)
	for i, e := range p.Entries {
		prefix := fmt.Sprintf("entries[%d]", i)
		if e.Source == "" {
			errs = append(errs, ValidationError{Field: prefix + ".source", Message: "source is required"})
			continue
		}
		// Expand ~ for duplicate detection.
		expanded := expandHome(e.Source)
		if seenSources[expanded] {
			errs = append(errs, ValidationError{
				Field:   prefix + ".source",
				Message: fmt.Sprintf("duplicate source: %s", e.Source),
			})
		}
		seenSources[expanded] = true

		if e.Preset != "" {
			if presets.ByID(e.Preset) == nil {
				errs = append(errs, ValidationError{
					Field:   prefix + ".preset",
					Message: fmt.Sprintf("unknown preset: %s", e.Preset),
				})
			}
		}
	}
	return errs
}

// ResolvedEntry is an entry with its source expanded and destination
// volume resolved to a concrete mount point.
type ResolvedEntry struct {
	Entry
	ExpandedSource string
	ResolvedDest   string
	VolumeName     string
	VolumeUUID     string
	PresetInfo     *presets.Preset
}

// ResolveVolume finds the mounted external volume matching the profile's
// VolumeRef. UUID matching is preferred; name matching is the fallback.
// Returns an error if no match is found.
func ResolveVolume(ref VolumeRef, vols []disks.Volume) (*disks.Volume, error) {
	if ref.UUID != "" {
		for i := range vols {
			if vols[i].UUID == ref.UUID {
				return &vols[i], nil
			}
		}
		// UUID was specified but not found — don't fall back to name.
		return nil, fmt.Errorf("volume with UUID %q not mounted", ref.UUID)
	}
	if ref.Name != "" {
		for i := range vols {
			if vols[i].Name == ref.Name {
				return &vols[i], nil
			}
		}
		return nil, fmt.Errorf("volume named %q not mounted", ref.Name)
	}
	return nil, fmt.Errorf("no volume reference specified")
}

// Resolve expands all entry sources and resolves the destination volume,
// producing concrete paths for planning or application.
func Resolve(p *Profile, vols []disks.Volume) ([]ResolvedEntry, error) {
	vol, err := ResolveVolume(p.Volume, vols)
	if err != nil {
		return nil, err
	}

	resolved := make([]ResolvedEntry, 0, len(p.Entries))
	for _, e := range p.Entries {
		src := expandHome(e.Source)
		if src == "" {
			return nil, fmt.Errorf("cannot expand source: %s", e.Source)
		}

		dest := e.Destination
		if dest == "" {
			dest = filepath.Join(vol.MountPoint, "extmover", filepath.Base(src))
		} else {
			dest = expandHome(dest)
			// If destination is relative, place it under the volume.
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(vol.MountPoint, "extmover", dest)
			}
		}

		re := ResolvedEntry{
			Entry:          e,
			ExpandedSource: src,
			ResolvedDest:   dest,
			VolumeName:     vol.Name,
			VolumeUUID:     vol.UUID,
		}
		if e.Preset != "" {
			re.PresetInfo = presets.ByID(e.Preset)
		}
		resolved = append(resolved, re)
	}
	return resolved, nil
}

// Load reads and parses a profile from a JSON file.
func Load(path string) (*Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read profile: %w", err)
	}
	var p Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse profile: %w", err)
	}
	return &p, nil
}

// Save writes a profile to a JSON file with indentation.
func Save(p *Profile, path string) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profile: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write profile: %w", err)
	}
	return nil
}

// Diff compares two profiles and returns human-readable differences.
func Diff(a, b *Profile) []string {
	var diffs []string

	if a.Version != b.Version {
		diffs = append(diffs, fmt.Sprintf("version: %d -> %d", a.Version, b.Version))
	}
	if a.Name != b.Name {
		diffs = append(diffs, fmt.Sprintf("name: %q -> %q", a.Name, b.Name))
	}
	if a.Description != b.Description {
		diffs = append(diffs, fmt.Sprintf("description: %q -> %q", a.Description, b.Description))
	}
	if a.Volume != b.Volume {
		diffs = append(diffs, fmt.Sprintf("volume: %+v -> %+v", a.Volume, b.Volume))
	}

	// Compare entries by source.

aEntries := make(map[string]Entry)
	for _, e := range a.Entries {
		aEntries[expandHome(e.Source)] = e
	}
	bEntries := make(map[string]Entry)
	for _, e := range b.Entries {
		bEntries[expandHome(e.Source)] = e
	}

	for src, ea := range aEntries {
		eb, ok := bEntries[src]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("removed entry: %s", src))
			continue
		}
		if ea.Preset != eb.Preset {
			diffs = append(diffs, fmt.Sprintf("entry %s: preset %q -> %q", src, ea.Preset, eb.Preset))
		}
		if ea.Destination != eb.Destination {
			diffs = append(diffs, fmt.Sprintf("entry %s: destination %q -> %q", src, ea.Destination, eb.Destination))
		}
	}
	for src := range bEntries {
		if _, ok := aEntries[src]; !ok {
			diffs = append(diffs, fmt.Sprintf("added entry: %s", src))
		}
	}
	return diffs
}

// expandHome expands a leading ~ to the user's home directory.
func expandHome(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return home
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, path[2:])
	}
	return path
}

// Schedule is the dependency ordering for a profile apply.
type Schedule struct {
	// Levels groups entry indexes into execution levels; level 0 runs
	// first. Entries within one level are mutually independent and may
	// run concurrently.
	Levels [][]int
	// Deps[i] lists the entry indexes that must complete before entry i.
	Deps [][]int
}

// PlanSchedule derives the dependency ordering for applying resolved
// entries. An entry whose source nests another entry's source must move
// AFTER it: relocating a parent first would carry the child's real data
// inside the parent's move and strand the child's registry entry, while
// relocating the child first leaves a symlink that the parent move
// preserves as-is. Descendants therefore move first, and entries in the
// same level nest nothing, so they may run concurrently. Nesting is
// detected on the cleaned, expanded source spellings and is a strict
// partial order, so the schedule is always acyclic.
func PlanSchedule(entries []ResolvedEntry) Schedule {
	n := len(entries)
	if n == 0 {
		return Schedule{}
	}
	deps := make([][]int, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i != j && nests(entries[i].ExpandedSource, entries[j].ExpandedSource) {
				deps[i] = append(deps[i], j)
			}
		}
	}
	level := make([]int, n)
	computed := make([]bool, n)
	var compute func(i int) int
	compute = func(i int) int {
		if computed[i] {
			return level[i]
		}
		computed[i] = true
		l := 0
		for _, d := range deps[i] {
			if dl := compute(d) + 1; dl > l {
				l = dl
			}
		}
		level[i] = l
		return l
	}
	maxLevel := 0
	for i := 0; i < n; i++ {
		if l := compute(i); l > maxLevel {
			maxLevel = l
		}
	}
	levels := make([][]int, maxLevel+1)
	for i := 0; i < n; i++ {
		levels[level[i]] = append(levels[level[i]], i)
	}
	return Schedule{Levels: levels, Deps: deps}
}

// nests reports whether path lies strictly inside ancestor, comparing
// cleaned spellings at a path-component boundary so that /foo/bar does
// not nest /foo/barley.
func nests(ancestor, path string) bool {
	a := filepath.Clean(ancestor)
	p := filepath.Clean(path)
	if a == p {
		return false
	}
	prefix := a
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(p, prefix)
}

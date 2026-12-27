package mover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"extmover/internal/registry"
)

// ErrNoStoredManifest reports that an entry has no persisted manifest, so
// verify cannot answer anything about its external copy. This is the state
// of every entry moved before manifests existed (and imported entries); it
// must surface as a failure, never as a pass.
var ErrNoStoredManifest = errors.New("no stored manifest for this entry")

// manifestVersion is the stored manifest file format version. Version 2
// records the setuid/setgid/sticky bits alongside the permission bits
// (fc19611); version 1 manifests predate that recording. The loader
// accepts both — see loadStoredManifest for the compatibility semantics.
const manifestVersion = 2

// manifestVersionSpecialBits is the first version whose manifests record
// the special mode bits; comparisons against older stored manifests mask
// those bits on the live side so pre-existing entries do not show
// permanent drift (fresh-review finding F17).
const manifestVersionSpecialBits = 2

// maxStoredManifestBytesDefault caps how large a stored manifest file may
// be. Only extmover writes these files, and manifests of real trees stay
// far below the cap (~240 bytes of JSON per node, so the ceiling still
// admits roughly a million nodes); anything larger is not a manifest this
// tool wrote, and reading it into memory first would let a swapped-in file
// dictate the process's allocation.
const maxStoredManifestBytesDefault = 256 << 20

// maxStoredManifestBytes is the ceiling in force. A variable seeded from
// the constant only so tests can shrink it; production code must treat it
// as the constant's value.
var maxStoredManifestBytes = int64(maxStoredManifestBytesDefault)

// ErrManifestTooLarge reports that a stored manifest file is over the byte
// ceiling, so it was rejected before its contents were read.
var ErrManifestTooLarge = errors.New("stored manifest exceeds size limit")

// ErrManifestTrailingData reports that a stored manifest file carries bytes
// after its single JSON document.
var ErrManifestTrailingData = errors.New("trailing data after stored manifest")

// ErrManifestIdentity reports that the manifest stored for an entry names a
// different one: the manifest's EntryID, Source, or ExternalPath disagrees
// with the live registry entry, so the file was copied from another entry
// or the registry entry was edited after the manifest was written. Holding
// the external copy to another entry's baseline could pass foreign bytes
// off as this entry's data, so every manifest read refuses before the
// external copy is walked or hashed.
var ErrManifestIdentity = errors.New("stored manifest belongs to a different entry")

// ManifestIdentityMismatch is the typed identity refusal; errors.Is matches
// it to ErrManifestIdentity. The Live fields hold the registry entry's
// values, the Stored fields the values recorded in the manifest that was
// loaded for it.
type ManifestIdentityMismatch struct {
	ManifestPath       string
	LiveEntryID        string
	StoredEntryID      string
	LiveSource         string
	StoredSource       string
	LiveExternalPath   string
	StoredExternalPath string
}

func (e *ManifestIdentityMismatch) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", ErrManifestIdentity, e.ManifestPath)
	if e.StoredEntryID != e.LiveEntryID {
		fmt.Fprintf(&b, "\n  entry_id: manifest %q, registry %q", e.StoredEntryID, e.LiveEntryID)
	}
	if manifestIdentityPath(e.StoredSource) != manifestIdentityPath(e.LiveSource) {
		fmt.Fprintf(&b, "\n  source: manifest %q, registry %q", e.StoredSource, e.LiveSource)
	}
	if manifestIdentityPath(e.StoredExternalPath) != manifestIdentityPath(e.LiveExternalPath) {
		fmt.Fprintf(&b, "\n  external_path: manifest %q, registry %q", e.StoredExternalPath, e.LiveExternalPath)
	}
	b.WriteString("\nrefusing to hold this copy to another entry's baseline. If the current pairing is right, write a fresh baseline: extmover verify <source> --baseline")
	return b.String()
}

// Unwrap keeps errors.Is(err, ErrManifestIdentity) working while the
// concrete type stays distinguishable from drift, absence, and corruption.
func (e *ManifestIdentityMismatch) Unwrap() error { return ErrManifestIdentity }

// manifestIdentityPath normalizes a manifest identity path lexically:
// absolute and cleaned, so trailing separators and redundant segments are
// aliases of the same path. Symlinks are deliberately not resolved and case
// is deliberately not folded: distinct spellings that reach distinct files
// must stay distinct.
func manifestIdentityPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return abs
}

// checkStoredManifestIdentity enforces the identity a StoredManifest
// records: a manifest loaded by entry id must name that entry, its source,
// and its external copy. Anything else is a foreign manifest, refused with
// a *ManifestIdentityMismatch.
func checkStoredManifestIdentity(stored StoredManifest, e *registry.Entry) error {
	if stored.EntryID == e.ID &&
		manifestIdentityPath(stored.Source) == manifestIdentityPath(e.Source) &&
		manifestIdentityPath(stored.ExternalPath) == manifestIdentityPath(e.ExternalPath) {
		return nil
	}
	return &ManifestIdentityMismatch{
		ManifestPath:       ManifestPath(e.ID),
		LiveEntryID:        e.ID,
		StoredEntryID:      stored.EntryID,
		LiveSource:         e.Source,
		StoredSource:       stored.Source,
		LiveExternalPath:   e.ExternalPath,
		StoredExternalPath: stored.ExternalPath,
	}
}

// loadEntryStoredManifest loads the manifest persisted for e and refuses a
// foreign one before the caller touches the external copy. VerifyEntry and
// the restore/undo drift gate both load through here, so the identity
// contract holds on every manifest read.
func loadEntryStoredManifest(e *registry.Entry) (StoredManifest, error) {
	stored, err := loadStoredManifest(e.ID)
	if err != nil {
		return StoredManifest{}, err
	}
	if err := checkStoredManifestIdentity(stored, e); err != nil {
		return StoredManifest{}, err
	}
	return stored, nil
}

// ManifestsDir is where per-entry manifests live: beside the registry, not
// on the external disk, so the external copy stays byte-identical to what
// the move verified.
func ManifestsDir() string {
	return filepath.Join(registry.Dir(), "manifests")
}

// ManifestPath is the stored manifest of the entry with the given ID.
func ManifestPath(entryID string) string {
	return filepath.Join(ManifestsDir(), entryID+".json")
}

// StoredManifest is the persisted form of a manifest: the same per-node
// records buildManifest produces, plus the identity of the entry it
// belongs to, so a stray file can never be mistaken for another entry's
// baseline. Paths are slash-separated and relative to the external copy,
// with the copy root keyed as ".".
type StoredManifest struct {
	Version      int                      `json:"version"`
	EntryID      string                   `json:"entry_id"`
	Source       string                   `json:"source"`
	ExternalPath string                   `json:"external_path"`
	CreatedAt    time.Time                `json:"created_at"`
	Entries      map[string]manifestEntry `json:"entries"`
}

// newStoredManifest snapshots m (the map move/verify built) into the stored
// form. manifestEntry values are copied by value; the XAttrs maps are
// shared, which is safe because manifests are treated as immutable once
// written.
func newStoredManifest(entryID, source, externalPath string, m map[string]manifestEntry) StoredManifest {
	return StoredManifest{
		Version:      manifestVersion,
		EntryID:      entryID,
		Source:       source,
		ExternalPath: externalPath,
		CreatedAt:    time.Now().UTC(),
		Entries:      m,
	}
}

// syncManifestDir fsyncs the manifests dir so a just-renamed manifest is
// durable.
func syncManifestDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open manifests dir: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync manifests dir: %w", err)
	}
	return nil
}

// persistManifest snapshots m and durably writes it as the entry's
// manifest.
func persistManifest(entryID, source, externalPath string, m map[string]manifestEntry) error {
	return persistStoredManifest(newStoredManifest(entryID, source, externalPath, m))
}

// persistStoredManifest durably writes the manifest: serialize, write a
// unique temp file in the manifests dir, fsync, rename over the target,
// fsync the dir — the same crash-safety regime as the registry.
func persistStoredManifest(stored StoredManifest) error {
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	// Write-side ceiling, mirroring the read-side one in
	// loadStoredManifest: never persist a manifest this version would
	// refuse to read back. Without this, moving a tree with more nodes
	// than the cap could baseline succeeded and left a manifest that
	// verify could not read and restore/undo refused on permanently.
	// In Move this runs before the source is touched, so the refusal is
	// clean; on re-baseline the previous manifest stays untouched.
	if int64(len(data)) > maxStoredManifestBytes {
		return fmt.Errorf("%w: refusing to write a %d-byte manifest that this version cannot read back (limit %d); the tree has too many nodes to baseline — trim it below the limit and re-run", ErrManifestTooLarge, len(data), maxStoredManifestBytes)
	}
	dir := ManifestsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create manifests dir: %w", err)
	}
	f, err := os.CreateTemp(dir, filepath.Base(stored.EntryID)+".json.tmp-*")
	if err != nil {
		return fmt.Errorf("create manifest temp: %w", err)
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		if !committed {
			f.Close()
			os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("write manifest temp: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync manifest temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close manifest temp: %w", err)
	}
	if err := os.Rename(tmpPath, ManifestPath(stored.EntryID)); err != nil {
		return fmt.Errorf("replace manifest: %w", err)
	}
	committed = true
	return syncManifestDir(dir)
}

func removeStoredManifest(entryID string) error {
	// Deletes the entry's stored manifest if present. Used when the entry
	// ceases to exist without ever being registered (pre-publish move
	// refusals) or is untracked (restore/undo), so orphaned baselines
	// keyed by dead entry IDs do not accumulate in the state dir.
	err := os.Remove(ManifestPath(entryID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// loadStoredManifest reads a stored manifest. A missing file is reported as
// ErrNoStoredManifest so callers can distinguish the unbaseline-d state
// from corruption. Files over maxStoredManifestBytes are rejected before
// their contents are read, and the payload must be exactly one JSON object
// with nothing but whitespace after it.
func loadStoredManifest(entryID string) (StoredManifest, error) {
	path := ManifestPath(entryID)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return StoredManifest{}, fmt.Errorf("%w: moved before manifests were kept; write one with: extmover verify <source> --baseline", ErrNoStoredManifest)
	}
	if err != nil {
		return StoredManifest{}, fmt.Errorf("read manifest %s: %w", path, err)
	}
	defer f.Close()

	// The Stat check refuses an oversized file before any allocation; the
	// limited read keeps a file grown between Stat and read from turning
	// the same refusal back into an unbounded one.
	fi, err := f.Stat()
	if err != nil {
		return StoredManifest{}, fmt.Errorf("read manifest %s: %w", path, err)
	}
	if fi.Size() > maxStoredManifestBytes {
		return StoredManifest{}, fmt.Errorf("%w: %s is %d bytes, limit is %d; to recover, delete the manifest file (verify, restore, and undo fall back to the no-baseline path) or trim the tree and re-baseline with verify --baseline", ErrManifestTooLarge, path, fi.Size(), maxStoredManifestBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStoredManifestBytes+1))
	if err != nil {
		return StoredManifest{}, fmt.Errorf("read manifest %s: %w", path, err)
	}
	if int64(len(data)) > maxStoredManifestBytes {
		return StoredManifest{}, fmt.Errorf("%w: %s is over %d bytes; to recover, delete the manifest file (verify, restore, and undo fall back to the no-baseline path) or trim the tree and re-baseline with verify --baseline", ErrManifestTooLarge, path, maxStoredManifestBytes)
	}

	// Exactly one JSON object: a second Decode must hit end of input, so
	// trailing whitespace passes and any other trailing byte is corruption.
	dec := json.NewDecoder(bytes.NewReader(data))
	var stored StoredManifest
	if err := dec.Decode(&stored); err != nil {
		return StoredManifest{}, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return StoredManifest{}, fmt.Errorf("%w: %s", ErrManifestTrailingData, path)
	}
	if stored.Version != 1 && stored.Version != manifestVersion {
		return StoredManifest{}, fmt.Errorf("manifest %s has unsupported version %d", path, stored.Version)
	}
	// Compatibility normalization (fresh-review finding F17): fc19611
	// began recording the special mode bits without bumping the format
	// version, so a version-1 file may either predate that recording
	// (bits absent — compare with the bits masked on the live side, the
	// semantics it was written with) or come from the short unreleased
	// window that recorded them in a version-1 file. Evidence decides:
	// a version-1 manifest whose entries carry special bits was written
	// by the new recorder and keeps full semantics.
	if stored.Version == 1 && manifestHasSpecialBits(stored.Entries) {
		stored.Version = manifestVersionSpecialBits
	}
	return stored, nil
}

// manifestHasSpecialBits reports whether any entry's recorded mode carries
// the setuid/setgid/sticky bits.
func manifestHasSpecialBits(m map[string]manifestEntry) bool {
	for _, e := range m {
		if e.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			return true
		}
	}
	return false
}

// checkRemountContent verifies, read-only, that the content at newPath
// matches the entry's stored manifest, and returns the verified manifest
// so the caller can re-anchor it without hashing the tree a second time
// (Repair runs under the registry lock, and a full-tree SHA-256 twice
// roughly doubles the lock hold time). Manifest node paths are relative
// to the copy root, so the comparison is independent of the mount point,
// and a mismatch refuses the repair rather than relinking to unverified
// bytes. A nil manifest with a nil error means the entry has no stored
// manifest — nothing to verify or re-anchor.
func checkRemountContent(e *registry.Entry, newPath string) (*StoredManifest, error) {
	stored, err := loadStoredManifest(e.ID)
	if err != nil {
		if errors.Is(err, ErrNoStoredManifest) {
			return nil, nil
		}
		return nil, fmt.Errorf("repair refused: cannot load the stored manifest: %w", err)
	}
	if stored.EntryID != e.ID || manifestIdentityPath(stored.Source) != manifestIdentityPath(e.Source) {
		return nil, fmt.Errorf("repair refused: the stored manifest belongs to a different entry (identity mismatch)")
	}
	now, err := buildManifest(newPath)
	if err != nil {
		return nil, fmt.Errorf("repair refused: cannot read the remounted copy at %s: %w", newPath, err)
	}
	changed, missing, unexpected, _ := compareManifestDetailed(stored, now)
	if len(changed) > 0 || len(missing) > 0 || len(unexpected) > 0 {
		return nil, fmt.Errorf("repair refused: content at the remounted path %s does not match the stored manifest (%d changed, %d missing, %d unexpected); refusing to relink to unverified bytes — inspect both copies, then re-baseline with verify --baseline if the remounted copy is the one to keep", newPath, len(changed), len(missing), len(unexpected))
	}
	return &stored, nil
}

// reanchorStoredManifest re-persists the entry's stored manifest with its
// current ExternalPath identity after a remount repair updated the entry.
// Without this, the manifest would keep recording the old mount point and
// every later verify, restore, or undo would refuse with a manifest
// identity mismatch until a manual re-baseline. The manifest must be the
// one checkRemountContent verified moments ago: the content comparison is
// deliberately NOT repeated here — Repair holds the registry lock and a
// second full-tree hash would double the lock hold time, and bytes changed
// in the interim stay fail-visible as drift on the next verify rather than
// being silently re-baselined (the persisted manifest keeps the ORIGINAL
// content hashes; only the path identity is updated). A nil manifest means
// the entry has no stored manifest — nothing to re-anchor.
func reanchorStoredManifest(e *registry.Entry, stored *StoredManifest) error {
	if stored == nil {
		return nil
	}
	if stored.EntryID != e.ID || manifestIdentityPath(stored.Source) != manifestIdentityPath(e.Source) {
		return fmt.Errorf("re-anchor manifest: identity mismatch (the stored manifest belongs to a different entry)")
	}
	updated := *stored
	updated.ExternalPath = e.ExternalPath
	if err := persistStoredManifest(updated); err != nil {
		return fmt.Errorf("re-anchor manifest: %w", err)
	}
	return nil
}

// WriteBaselineManifest records the external copy's current state as the
// entry's manifest. This is the documented way to give pre-manifest entries
// a baseline: it is explicit, it hashes what is on disk right now, and it
// deliberately overwrites any earlier baseline.
func WriteBaselineManifest(e *registry.Entry) (StoredManifest, error) {
	if _, err := os.Stat(e.ExternalPath); err != nil {
		return StoredManifest{}, fmt.Errorf("%w: %s", ErrExternalMissing, e.ExternalPath)
	}
	m, err := buildManifest(e.ExternalPath)
	if err != nil {
		return StoredManifest{}, fmt.Errorf("manifest external copy: %w", err)
	}
	stored := newStoredManifest(e.ID, e.Source, e.ExternalPath, m)
	if err := persistStoredManifest(stored); err != nil {
		return StoredManifest{}, err
	}
	return stored, nil
}

// VerifyDiff is one changed node: its manifest-relative path and the
// human-readable reasons it no longer matches. Details never quote content.
type VerifyDiff struct {
	Path    string   `json:"path"`
	Details []string `json:"details"`
}

// VerifyResult is the per-file outcome of comparing an external copy with
// its manifest. Missing lists manifest nodes absent from the copy,
// Unexpected lists copy nodes absent from the manifest, and Changed lists
// nodes present in both that differ. FilesMatched counts regular files
// that verified; every node kind is checked, but only files are counted.
// Verifiable is false only when no stored manifest existed, in which case
// the lists are empty and OK is false — an unverifiable entry is never a
// pass.
type VerifyResult struct {
	OK           bool         `json:"ok"`
	Verifiable   bool         `json:"verifiable"`
	Source       string       `json:"source,omitempty"`
	ExternalPath string       `json:"external_path,omitempty"`
	ManifestPath string       `json:"manifest_path,omitempty"`
	ManifestAt   *time.Time   `json:"manifest_written_at,omitempty"`
	FilesMatched int          `json:"files_matched"`
	Changed      []VerifyDiff `json:"changed,omitempty"`
	Missing      []string     `json:"missing,omitempty"`
	Unexpected   []string     `json:"unexpected,omitempty"`
}

// VerifyEntry re-walks the external copy of a tracked entry and compares it
// node-for-node against the manifest persisted at move time: relative
// paths, kinds, SHA-256 content, sizes, permission modes, symlink targets,
// and extended attributes where supported. It never writes and never
// repairs. A manifest naming a different entry fails with a
// *ManifestIdentityMismatch before the external copy is touched; a missing
// external copy fails with ErrExternalMissing; a missing manifest fails
// with ErrNoStoredManifest.
func VerifyEntry(e *registry.Entry) (VerifyResult, error) {
	stored, err := loadEntryStoredManifest(e)
	if err != nil {
		return VerifyResult{OK: false, Verifiable: false}, err
	}
	if _, err := os.Stat(e.ExternalPath); err != nil {
		return VerifyResult{OK: false, Verifiable: true}, fmt.Errorf("%w: %s", ErrExternalMissing, e.ExternalPath)
	}
	got, err := buildManifest(e.ExternalPath)
	if err != nil {
		return VerifyResult{OK: false, Verifiable: true}, fmt.Errorf("manifest external copy: %w", err)
	}

	created := stored.CreatedAt
	res := VerifyResult{
		Verifiable:   true,
		Source:       e.Source,
		ExternalPath: e.ExternalPath,
		ManifestPath: ManifestPath(e.ID),
		ManifestAt:   &created,
	}
	res.Changed, res.Missing, res.Unexpected, res.FilesMatched = compareManifestDetailed(stored, got)
	res.OK = len(res.Changed) == 0 && len(res.Missing) == 0 && len(res.Unexpected) == 0
	return res, nil
}

// maxReportedDriftPaths bounds how many example paths a DriftError lists
// inline; the rest are summarized as counts.
const maxReportedDriftPaths = 5

// DriftError reports that the external copy no longer matches the manifest
// persisted at move time (or last re-baselined). Restore and Undo refuse
// with it before anything is written: proceeding would promote the drifted
// external bytes to the sole copy of the data. Operation names the refused
// command ("restore" or "undo"); callers set it on the error they return.
type DriftError struct {
	Operation  string
	Source     string
	Changed    []VerifyDiff
	Missing    []string
	Unexpected []string
}

func (e *DriftError) Error() string {
	op := e.Operation
	if op == "" {
		op = "operation"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s refused: the external copy drifted from the stored manifest (%d changed, %d missing, %d unexpected)",
		op, len(e.Changed), len(e.Missing), len(e.Unexpected))
	if examples, more := e.examplePaths(); len(examples) > 0 {
		b.WriteString(":")
		for _, p := range examples {
			b.WriteString("\n  " + p)
		}
		if more > 0 {
			fmt.Fprintf(&b, "\n  and %d more", more)
		}
	}
	fmt.Fprintf(&b, "\n%s would make the drifted external copy the only copy of this data. Inspect the drift:\n  extmover verify %s\nIf the current external state is correct, accept it as the new baseline, then run %s again:\n  extmover verify %s --baseline",
		op, e.Source, op, e.Source)
	return b.String()
}

// examplePaths renders up to maxReportedDriftPaths example paths, changed
// first, then missing, then unexpected, and returns the overflow count.
func (e *DriftError) examplePaths() (paths []string, more int) {
	return exampleDriftPaths(e.Changed, e.Missing, e.Unexpected)
}

// exampleDriftPaths is examplePaths as a free function so drift summaries
// outside DriftError (CheckExternalDrift) share the same bounded rendering.
func exampleDriftPaths(changed []VerifyDiff, missing, unexpected []string) (paths []string, more int) {
	for _, d := range changed {
		paths = append(paths, "changed: "+d.Path)
	}
	for _, p := range missing {
		paths = append(paths, "missing: "+p)
	}
	for _, p := range unexpected {
		paths = append(paths, "unexpected: "+p)
	}
	if len(paths) > maxReportedDriftPaths {
		return paths[:maxReportedDriftPaths], len(paths) - maxReportedDriftPaths
	}
	return paths, 0
}

// CheckExternalDrift compares the external copy's current content against
// the manifest persisted for e (at move time or the last re-baseline) and
// reports whether they differ. It is strictly read-only: it never writes
// the manifest, the external copy, or the registry.
//
// drifted is true only when a comparison actually ran and found
// differences; summary then describes them (counts plus bounded example
// paths, never file content). Any non-nil error means the comparison could
// not be performed, which is not itself drift:
//   - no stored manifest (pre-manifest move or import): err wraps
//     ErrNoStoredManifest — there is no baseline to drift from;
//   - foreign manifest: err is a *ManifestIdentityMismatch (errors.Is
//     matches ErrManifestIdentity);
//   - missing external copy: err wraps ErrExternalMissing;
//   - corrupt or unreadable manifest or copy: the underlying error.
//
// Callers that only warn (the monitor) treat any error as "cannot assess",
// not as drift; callers that act (restore/undo) already refuse on these
// errors via storedManifestGate, so no destructive operation proceeds on
// an unassessable baseline.
func CheckExternalDrift(e *registry.Entry) (drifted bool, summary string, err error) {
	stored, err := loadEntryStoredManifest(e)
	if err != nil {
		return false, "", err
	}
	if _, err := os.Stat(e.ExternalPath); err != nil {
		return false, "", fmt.Errorf("%w: %s", ErrExternalMissing, e.ExternalPath)
	}
	got, err := buildManifest(e.ExternalPath)
	if err != nil {
		return false, "", fmt.Errorf("manifest external copy: %w", err)
	}
	changed, missing, unexpected, _ := compareManifestDetailed(stored, got)
	if len(changed) == 0 && len(missing) == 0 && len(unexpected) == 0 {
		return false, "", nil
	}
	return true, driftSummary(changed, missing, unexpected), nil
}

// driftSummary renders the comparison outcome the way DriftError lists
// example paths: counts first, then up to maxReportedDriftPaths examples.
func driftSummary(changed []VerifyDiff, missing, unexpected []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d changed, %d missing, %d unexpected", len(changed), len(missing), len(unexpected))
	if paths, more := exampleDriftPaths(changed, missing, unexpected); len(paths) > 0 {
		b.WriteString(": ")
		b.WriteString(strings.Join(paths, "; "))
		if more > 0 {
			fmt.Fprintf(&b, "; and %d more", more)
		}
	}
	return b.String()
}

// checkStoredManifest compares the external copy's current manifest (got)
// against the manifest persisted at move time for e. A clean copy returns
// nil; drift returns a *DriftError. A manifest naming a different entry
// returns a *ManifestIdentityMismatch before any comparison. An entry with
// no stored manifest (moved before manifests were kept, or imported)
// returns an error wrapping ErrNoStoredManifest — callers warn and keep
// the pre-manifest behaviour.
// Any other error, such as a corrupt manifest file, is returned as-is and
// must refuse the operation: corruption is never a pass.
func checkStoredManifest(e *registry.Entry, got map[string]manifestEntry) error {
	stored, err := loadEntryStoredManifest(e)
	if err != nil {
		return err
	}
	changed, missing, unexpected, _ := compareManifestDetailed(stored, got)
	if len(changed) == 0 && len(missing) == 0 && len(unexpected) == 0 {
		return nil
	}
	return &DriftError{Source: e.Source, Changed: changed, Missing: missing, Unexpected: unexpected}
}

// ErrExternalChangedMidOperation marks an external copy that changed while
// a restore or undo was copying from it. Edits through the managed symlink
// land in the external tree, so deleting that tree after the copy would
// destroy edits the verified staging copy does not contain.
var ErrExternalChangedMidOperation = errors.New("external copy changed while the operation was in progress")

// verifyExternalUnchanged re-builds the external copy's manifest and
// compares it against the baseline the staging copy was verified against.
// Restore and Undo call it immediately before their destructive step: any
// difference refuses the operation cleanly — symlink, external copy and
// registry untouched, only the staging copy discarded. This closes the
// window the pre-copy drift gate cannot see: edits made through the
// managed symlink while the minutes-long copy ran.
func verifyExternalUnchanged(op, externalPath string, baseline map[string]manifestEntry) error {
	now, err := buildManifest(externalPath)
	if err != nil {
		return fmt.Errorf("%s: re-verify external copy before deleting it: %w", op, err)
	}
	if diffs := compareManifests(baseline, now); len(diffs) > 0 {
		return fmt.Errorf("%w: %s changed during the %s — edits through the managed symlink land in the external tree, and deleting it would destroy them; nothing was modified, re-run the operation: %s",
			ErrExternalChangedMidOperation, externalPath, op, strings.Join(diffs, "; "))
	}
	return nil
}

// storedManifestGate applies the drift gate shared by Restore and Undo,
// right after each builds the external copy's manifest and before any
// write. Drift refuses with the *DriftError (named for op); a missing
// stored manifest is exactly one stderr warning line and today's
// behaviour; any other manifest error refuses.
func storedManifestGate(op string, e *registry.Entry, got map[string]manifestEntry) error {
	err := checkStoredManifest(e, got)
	if err == nil {
		return nil
	}
	var drift *DriftError
	if errors.As(err, &drift) {
		drift.Operation = op
		return drift
	}
	if errors.Is(err, ErrNoStoredManifest) {
		fmt.Fprintf(os.Stderr, "warning: skipping stored-manifest drift check for %s: %v\n", ManifestPath(e.ID), err)
		return nil
	}
	return err
}

// compareManifestDetailed classifies the differences between the stored
// manifest and the current copy (got). Every list is sorted by path for
// stable reporting. Changed reuses the fidelity comparison's per-entry
// reasoning, so verify and the move-time fidelity check can never disagree
// about what "changed" means.
//
// Compatibility (fresh-review finding F17): a stored manifest older than
// manifestVersionSpecialBits predates special-bit recording, so the live
// side is compared with those bits masked — the semantics the old manifest
// was written with. Entries baselined before fc19611 therefore keep
// comparing equal instead of showing permanent drift; re-baselining with
// verify --baseline upgrades them to full special-bit detection. The
// blind spot this keeps (a special bit gained on an old-baseline entry is
// invisible until re-baseline) is exactly the pre-fc19611 behaviour.
func compareManifestDetailed(stored StoredManifest, got map[string]manifestEntry) (changed []VerifyDiff, missing, unexpected []string, matchedFiles int) {
	want := stored.Entries
	if stored.Version < manifestVersionSpecialBits {
		got = maskSpecialBits(got)
	}
	for p, w := range want {
		g, ok := got[p]
		if !ok {
			missing = append(missing, displayPath(p))
			continue
		}
		if details := entryDiffs(p, w, g); len(details) > 0 {
			changed = append(changed, VerifyDiff{Path: displayPath(p), Details: details})
			continue
		}
		if w.Kind == "file" {
			matchedFiles++
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			unexpected = append(unexpected, displayPath(p))
		}
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].Path < changed[j].Path })
	sort.Strings(missing)
	sort.Strings(unexpected)
	return changed, missing, unexpected, matchedFiles
}

// maskSpecialBits returns a copy of m with the setuid/setgid/sticky bits
// cleared from every recorded mode — the comparison semantics manifests
// predating manifestVersionSpecialBits were written with.
func maskSpecialBits(m map[string]manifestEntry) map[string]manifestEntry {
	out := make(map[string]manifestEntry, len(m))
	for p, e := range m {
		e.Mode &^= fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
		out[p] = e
	}
	return out
}

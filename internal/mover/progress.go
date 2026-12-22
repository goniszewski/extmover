package mover

import (
	"strconv"
	"strings"
)

// ProgressPhase identifies a stage of a move, restore, or undo operation.
// Phases are emitted in order; consumers can render phase-appropriate UI.
// PhaseMeasuring is emitted by the read-only `presets --sizes` survey,
// which reports per-candidate progress through the same event shape.
type ProgressPhase string

const (
	PhaseMeasuring  ProgressPhase = "measuring"
	PhasePreflight  ProgressPhase = "preflight"
	PhaseManifest   ProgressPhase = "manifest"
	PhaseCopy       ProgressPhase = "copy"
	PhaseVerify     ProgressPhase = "verify"
	PhasePublish    ProgressPhase = "publish"
	PhaseRegister   ProgressPhase = "register"
	PhaseReclaim    ProgressPhase = "reclaim"
	PhaseCompleted  ProgressPhase = "completed"
)

// ProgressEvent is a structured progress notification emitted during
// Move, Restore, and Undo. It supplements the raw-line ProgressFn with
// machine-readable phase, byte, and file counts so that CLI, TUI, and
// future GUI consumers can render rich progress without parsing rsync
// output.
//
// BytesTotal and FilesTotal are populated from the source manifest when
// known (phases after PhaseManifest). They are zero during PhasePreflight
// and PhaseManifest until the manifest completes.
type ProgressEvent struct {
	Phase       ProgressPhase `json:"phase"`
	BytesDone   int64         `json:"bytes_done"`
	BytesTotal  int64         `json:"bytes_total"`
	FilesDone   int64         `json:"files_done"`
	FilesTotal  int64         `json:"files_total"`
	CurrentFile string        `json:"current_file,omitempty"`
	Message     string        `json:"message,omitempty"`
}

// progressEmitter combines the structured callback and the legacy raw-line
// callback into a single dispatch point. Either may be nil.
type progressEmitter struct {
	structured func(ProgressEvent)
	raw        func(string)
}

func (p *progressEmitter) emit(ev ProgressEvent) {
	if p.structured != nil {
		p.structured(ev)
	}
	if p.raw != nil && ev.Message != "" {
		p.raw(ev.Message)
	}
}

func (p *progressEmitter) emitPhase(phase ProgressPhase, msg string) {
	p.emit(ProgressEvent{Phase: phase, Message: msg})
}

// parseRsyncProgressLine attempts to extract byte counts from an rsync
// --progress output line. The openrsync 2.6.9 format is:
//
//	     1,234  45%  123.45kB/s    0:00:42
//	     1,234 100%  123.45kB/s    0:00:00
//
// Returns (bytesDone, ok). Lines that do not match the progress format
// (file lists, headers, errors) return ok=false.
func parseRsyncProgressLine(line string) (bytesDone int64, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, false
	}
	// First field is the byte count, possibly with thousands separators.
	byteStr := strings.ReplaceAll(fields[0], ",", "")
	n, err := strconv.ParseInt(byteStr, 10, 64)
	if err != nil {
		return 0, false
	}
	// Second field must be a percentage (contains '%').
	if !strings.HasSuffix(fields[1], "%") {
		return 0, false
	}
	return n, true
}

// manifestTotals computes aggregate byte and file counts from a manifest.
func manifestTotals(m map[string]manifestEntry) (bytes, files int64) {
	for _, e := range m {
		switch e.Kind {
		case "file":
			bytes += e.Size
			files++
		case "dir", "symlink", "other":
			files++
		}
	}
	return bytes, files
}

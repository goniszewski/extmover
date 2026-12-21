// Package fsevents wraps the macOS FSEvents API so extmover can detect
// filesystem changes — symlink replacements, external-copy removal, volume
// mounts — within milliseconds instead of a polling interval.
//
// FSEvents is an optional capability, not a core dependency: the package
// compiles on every platform. On macOS builds with cgo enabled it wraps the
// real API; everywhere else (non-darwin, or cgo disabled — e.g. the
// cross-compiled GOARCH=amd64 release build) NewWatcher returns
// ErrUnavailable and callers fall back to polling.
//
// The wrapper deliberately exposes raw event flags rather than interpreting
// them: consumers (the monitor) rescan state on any event, so a dropped or
// coalesced event costs a rescan, never correctness.
package fsevents

import "errors"

// ErrUnavailable is returned by NewWatcher on platforms without FSEvents
// (non-darwin, or darwin built without cgo).
var ErrUnavailable = errors.New("fsevents: FSEvents requires macOS and cgo")

// Event is one filesystem change notification. Path is the affected path;
// Flags is the raw FSEventStreamEventFlags bitmask; ID is the stream's event
// id (monotonic per stream, useful only for ordering within one Watcher).
type Event struct {
	Path  string
	Flags uint32
	ID    uint64
}

// Event flag bits, mirroring FSEventStreamEventFlags from
// <CoreServices/CoreServices.h>. Only the bits extmover interprets are
// named here; unknown bits are preserved in Event.Flags.
const (
	FlagMustScanSubDirs  uint32 = 0x00000001
	FlagUserDropped      uint32 = 0x00000002
	FlagKernelDropped    uint32 = 0x00000004
	FlagEventIDsWrapped  uint32 = 0x00000008
	FlagHistoryDone      uint32 = 0x00000010
	FlagRootChanged      uint32 = 0x00000020
	FlagMount            uint32 = 0x00000040
	FlagUnmount          uint32 = 0x00000080
	FlagItemCreated      uint32 = 0x00000100
	FlagItemRemoved      uint32 = 0x00000200
	FlagItemInodeMetaMod uint32 = 0x00000400
	FlagItemRenamed      uint32 = 0x00000800
	FlagItemModified     uint32 = 0x00001000
	FlagItemIsFile       uint32 = 0x00010000
	FlagItemIsDir        uint32 = 0x00020000
	FlagItemIsSymlink    uint32 = 0x00040000
)

// IsMount reports whether the event is a volume mount.
func (e Event) IsMount() bool { return e.Flags&FlagMount != 0 }

// IsUnmount reports whether the event is a volume unmount.
func (e Event) IsUnmount() bool { return e.Flags&FlagUnmount != 0 }

// MayHaveDropped reports whether FSEvents itself coalesced or dropped
// events (kernel/user dropped, must-scan-subdirs). Consumers should treat
// these as "rescan everything" hints.
func (e Event) MayHaveDropped() bool {
	return e.Flags&(FlagMustScanSubDirs|FlagUserDropped|FlagKernelDropped) != 0
}

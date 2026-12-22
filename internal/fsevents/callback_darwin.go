//go:build darwin && cgo

package fsevents

/*
#include <stdint.h>
*/
import "C"

import "sync"

// watchers maps watcher id → *Watcher for callback routing. A plain sync.Map
// (rather than runtime/cgo.Handle) is used deliberately: looking up an id
// that was already deleted returns ok=false instead of panicking, so a late
// FSEvents callback racing with Close drops the event instead of crashing
// the host process.
var watchers sync.Map

// extmoverFSEventsCallback is invoked from the C sink on FSEvents dispatch
// threads. It must not block: deliver takes the watcher mutex and does a
// non-blocking channel send.
//
//export extmoverFSEventsCallback
func extmoverFSEventsCallback(watcherID C.uintptr_t, path *C.char, flags C.uint32_t, eventID C.uint64_t) {
	v, ok := watchers.Load(uint64(watcherID))
	if !ok {
		// Watcher torn down (Close already ran); drop the late event.
		return
	}
	v.(*Watcher).deliver(Event{
		Path:  C.GoString(path),
		Flags: uint32(flags),
		ID:    uint64(eventID),
	})
}

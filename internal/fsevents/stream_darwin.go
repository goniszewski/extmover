//go:build darwin && cgo

package fsevents

/*
#cgo LDFLAGS: -framework CoreServices -framework CoreFoundation
#include <CoreServices/CoreServices.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

// extmoverFSEventsCallback is implemented in callback_darwin.go via
// //export. This declaration must match the prototype cgo generates in
// _cgo_export.h exactly (uintptr_t, char*, uint32_t, uint64_t) — the two
// are seen in separate translation units and must agree.
extern void extmoverFSEventsCallback(uintptr_t watcherID, char *path, uint32_t flags, uint64_t eventID);

typedef struct {
    FSEventStreamRef ref;
} extmover_stream;

// extmover_sink is the C-side FSEvents callback. It fans each event out to
// the exported Go function, which looks the watcher up by id. fileEvents
// mode is requested at stream creation, so eventPaths is a char** of C
// strings (no CFTypes flag).
static void extmover_sink(ConstFSEventStreamRef streamRef,
                          void *clientCallBackInfo,
                          size_t numEvents,
                          void *eventPaths,
                          const FSEventStreamEventFlags eventFlags[],
                          const FSEventStreamEventId eventIDs[]) {
    uintptr_t watcherID = (uintptr_t)clientCallBackInfo;
    char **paths = (char **)eventPaths;
    for (size_t i = 0; i < numEvents; i++) {
        extmoverFSEventsCallback(watcherID, paths[i],
                                 (uint32_t)eventFlags[i],
                                 (uint64_t)eventIDs[i]);
    }
}

// extmover_stream_create builds and schedules a stream over paths.
// Callbacks arrive on a global dispatch queue (FSEventStreamSetDispatchQueue),
// so no runloop management is needed; the Go side serializes delivery with a
// mutex. Returns NULL on failure.
static extmover_stream *extmover_stream_create(uintptr_t watcherID,
                                               char **paths,
                                               int numPaths,
                                               double latency) {
    if (numPaths <= 0) {
        return NULL;
    }
    CFMutableArrayRef cfPaths = CFArrayCreateMutable(kCFAllocatorDefault,
                                                     numPaths,
                                                     &kCFTypeArrayCallBacks);
    if (!cfPaths) {
        return NULL;
    }
    for (int i = 0; i < numPaths; i++) {
        CFStringRef p = CFStringCreateWithCString(kCFAllocatorDefault,
                                                  paths[i],
                                                  kCFStringEncodingUTF8);
        if (!p) {
            CFRelease(cfPaths);
            return NULL;
        }
        CFArrayAppendValue(cfPaths, p);
        CFRelease(p);
    }
    FSEventStreamContext ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.info = (void *)watcherID;
    // FileEvents gives per-file granularity (a symlink replacement reports
    // the exact path); NoDefer lowers delivery latency. SinceNow: we only
    // care about changes from now on, never history.
    FSEventStreamRef ref = FSEventStreamCreate(kCFAllocatorDefault,
                                               &extmover_sink,
                                               &ctx,
                                               cfPaths,
                                               kFSEventStreamEventIdSinceNow,
                                               latency,
                                               kFSEventStreamCreateFlagFileEvents |
                                                   kFSEventStreamCreateFlagNoDefer);
    CFRelease(cfPaths);
    if (!ref) {
        return NULL;
    }
    FSEventStreamSetDispatchQueue(ref,
                                  dispatch_get_global_queue(DISPATCH_QUEUE_PRIORITY_DEFAULT, 0));
    extmover_stream *s = (extmover_stream *)malloc(sizeof(extmover_stream));
    if (!s) {
        FSEventStreamInvalidate(ref);
        FSEventStreamRelease(ref);
        return NULL;
    }
    s->ref = ref;
    return s;
}

static int extmover_stream_start(extmover_stream *s) {
    return FSEventStreamStart(s->ref) ? 1 : 0;
}

// extmover_stream_destroy stops the stream and releases all resources.
// After FSEventStreamInvalidate the system delivers no new callbacks;
// callbacks already in flight are handled by the Go side's closed flag.
static void extmover_stream_destroy(extmover_stream *s) {
    if (!s) {
        return;
    }
    FSEventStreamStop(s->ref);
    FSEventStreamInvalidate(s->ref);
    FSEventStreamRelease(s->ref);
    free(s);
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// stream is the Go handle for a C extmover_stream. The C type itself is
// local to this file's preamble, so other files in the package only ever
// see this wrapper.
type stream struct {
	ref *C.extmover_stream
}

// streamCreate creates and schedules a stream over paths, delivering events
// to the watcher registered under watcherID. latency is in seconds.
func streamCreate(watcherID uint64, paths []string, latencySec float64) (*stream, error) {
	if len(paths) == 0 {
		return nil, errors.New("fsevents: no paths to watch")
	}
	cPaths := make([]*C.char, len(paths))
	for i, p := range paths {
		cPaths[i] = C.CString(p)
		defer C.free(unsafe.Pointer(cPaths[i]))
	}
	arr := C.malloc(C.size_t(len(paths)) * C.size_t(unsafe.Sizeof(uintptr(0))))
	if arr == nil {
		return nil, errors.New("fsevents: out of memory building path array")
	}
	defer C.free(arr)
	slice := (*[1 << 20]*C.char)(arr)[:len(paths):len(paths)]
	copy(slice, cPaths)

	s := C.extmover_stream_create(C.uintptr_t(watcherID), (**C.char)(arr), C.int(len(paths)), C.double(latencySec))
	if s == nil {
		return nil, errors.New("fsevents: FSEventStreamCreate failed")
	}
	return &stream{ref: s}, nil
}

// streamStart starts delivery. Returns false if the stream refused to start.
func streamStart(s *stream) bool {
	return C.extmover_stream_start(s.ref) != 0
}

// streamDestroy stops the stream and frees it. Safe to call once per stream.
func streamDestroy(s *stream) {
	C.extmover_stream_destroy(s.ref)
}

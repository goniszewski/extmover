package main

import (
	"bytes"
	"testing"
	"time"

	"extmover/internal/monitor"
)

// pinMonitorConstructors replaces the monitor constructor seams for the
// duration of a test.
func pinMonitorConstructors(t *testing.T, newFn func(opts ...monitor.Option) *monitor.Monitor, autoFn func(opts ...monitor.Option) (*monitor.Monitor, monitor.Backend)) {
	t.Helper()
	origNew, origAuto := monitorNew, monitorNewAuto
	monitorNew = newFn
	monitorNewAuto = autoFn
	t.Cleanup(func() { monitorNew, monitorNewAuto = origNew, origAuto })
}

func TestMonitorRejectsUnknownBackend(t *testing.T) {
	var out bytes.Buffer
	if code := runMonitor(&out, []string{"--backend", "bogus"}); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestMonitorFSEventsBackendRefusedWhenUnavailable(t *testing.T) {
	pinMonitorConstructors(t,
		func(opts ...monitor.Option) *monitor.Monitor { return monitor.New(opts...) },
		func(opts ...monitor.Option) (*monitor.Monitor, monitor.Backend) {
			return monitor.New(opts...), monitor.BackendPolling
		},
	)
	var out bytes.Buffer
	// --watch is required to reach backend construction at all: a one-shot
	// scan refuses watch-only flags before constructing anything.
	if code := runMonitor(&out, []string{"--watch", "--backend", "fsevents"}); code != 1 {
		t.Fatalf("exit code = %d, want 1 when FSEvents is unavailable", code)
	}
}

func TestMonitorExplicitPollingBackend(t *testing.T) {
	pinMonitorConstructors(t,
		func(opts ...monitor.Option) *monitor.Monitor { return monitor.New(opts...) },
		func(opts ...monitor.Option) (*monitor.Monitor, monitor.Backend) {
			t.Error("auto constructor must not be used for --backend polling")
			return nil, monitor.BackendPolling
		},
	)
	m, backend, err := newMonitorForBackend("polling", time.Second)
	if err != nil {
		t.Fatalf("newMonitorForBackend: %v", err)
	}
	if m == nil || backend != monitor.BackendPolling {
		t.Fatalf("backend = %v, want polling", backend)
	}
}

func TestMonitorOneShotRefusesWatchOnlyFlags(t *testing.T) {
	// No silent no-ops: --backend and --interval only affect continuous
	// watching, so a one-shot scan must refuse them instead of accepting
	// and ignoring them.
	for _, args := range [][]string{
		{"--backend", "polling"},
		{"--interval", "5s"},
		{"--backend", "auto", "--interval", "5s"},
	} {
		var out bytes.Buffer
		if code := runMonitor(&out, args); code != 1 {
			t.Errorf("runMonitor(%v) exit = %d, want 1", args, code)
		}
	}
}

// TestMonitorRefusesNonPositiveInterval pins the fresh-review finding:
// monitor --watch --interval 0s (or negative) used to reach
// time.NewTicker in the polling loop, which panics with a goroutine
// stack trace and exit 2. The construction chokepoint now refuses the
// value with exit 1 and a clear error, for every backend.
func TestMonitorRefusesNonPositiveInterval(t *testing.T) {
	for _, args := range [][]string{
		{"--watch", "--backend", "polling", "--interval", "0s"},
		{"--watch", "--backend", "polling", "--interval", "-5s"},
		{"--watch", "--interval", "0s"},
	} {
		var out bytes.Buffer
		if code := runMonitor(&out, args); code != 1 {
			t.Errorf("runMonitor(%v) exit = %d, want 1 (a non-positive interval must be refused, not panicked on)", args, code)
		}
	}
	// The chokepoint itself returns a descriptive error.
	if _, _, err := newMonitorForBackend("polling", 0); err == nil {
		t.Error("newMonitorForBackend(polling, 0) error = nil, want a refusal")
	}
	if _, _, err := newMonitorForBackend("auto", -time.Second); err == nil {
		t.Error("newMonitorForBackend(auto, -1s) error = nil, want a refusal")
	}
	// A positive interval still constructs fine.
	if _, _, err := newMonitorForBackend("polling", time.Second); err != nil {
		t.Errorf("newMonitorForBackend(polling, 1s) error = %v, want nil", err)
	}
}

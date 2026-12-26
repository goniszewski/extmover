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

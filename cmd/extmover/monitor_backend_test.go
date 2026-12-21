package main

import (
	"bytes"
	"testing"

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
	if code := runMonitor(&out, []string{"--backend", "fsevents"}); code != 1 {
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
	var out bytes.Buffer
	// No registry in the test environment: ScanOnce fails, but the backend
	// selection itself must succeed and reach the scan.
	code := runMonitor(&out, []string{"--backend", "polling"})
	if code != 0 && code != 1 {
		t.Fatalf("unexpected exit code %d", code)
	}
}

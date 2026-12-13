package registry

import (
	"errors"
	"strings"
	"testing"
)

func TestMutateAfterSaveDoesNotRunWhenDirectorySyncFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := seamSyncDir
	t.Cleanup(func() { seamSyncDir = old })
	seamSyncDir = func(_ string) error { return errors.New("injected registry directory sync failure") }
	called := false
	_, err := MutateAfterSave(func(r *Registry) error {
		r.Add(&Entry{Source: "/fixture/source", ExternalPath: "/fixture/copy"})
		return nil
	}, func() { called = true })
	if called || err == nil || !strings.Contains(err.Error(), "injected registry directory sync failure") {
		t.Fatalf("cleanup called=%v, error=%v", called, err)
	}
}

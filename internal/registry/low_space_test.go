package registry

import (
	"os"
	"testing"
)

func TestEffectiveLowSpaceDefaults(t *testing.T) {
	fresh := freshReg()
	got := fresh.EffectiveLowSpace("some-uuid")
	if got.Bytes != DefaultLowSpaceBytes || got.Disabled {
		t.Fatalf("fresh registry threshold = %+v, want bytes %d enabled", got, DefaultLowSpaceBytes)
	}

	// A nil registry resolves to the package default, so read paths never
	// need a nil check.
	var nilReg *Registry
	got = nilReg.EffectiveLowSpace("some-uuid")
	if got.Bytes != DefaultLowSpaceBytes || got.Disabled {
		t.Fatalf("nil registry threshold = %+v, want bytes %d enabled", got, DefaultLowSpaceBytes)
	}
}

func TestEffectiveLowSpacePrecedence(t *testing.T) {
	r := freshReg()
	r.LowSpace = &LowSpaceConfig{
		Default: &LowSpaceThreshold{Bytes: 100},
		Volumes: map[string]*LowSpaceThreshold{
			"vol-custom":   {Bytes: 7},
			"vol-off":      {Bytes: 100, Disabled: true},
			"vol-optin":    {Bytes: 42, Disabled: false},
			"vol-disabled": {Bytes: 0, Disabled: true},
		},
	}

	cases := map[string]LowSpaceThreshold{
		"vol-plain":    {Bytes: 100}, // global default
		"vol-custom":   {Bytes: 7},   // per-volume wins over default
		"vol-off":      {Bytes: 100, Disabled: true},
		"vol-optin":    {Bytes: 42},
		"vol-disabled": {Bytes: 0, Disabled: true},
	}
	for uuid, want := range cases {
		if got := r.EffectiveLowSpace(uuid); got != want {
			t.Errorf("EffectiveLowSpace(%q) = %+v, want %+v", uuid, got, want)
		}
	}
}

func TestLowSpaceConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		config  *LowSpaceConfig
		wantErr bool
	}{
		{"nil is valid", nil, false},
		{"positive default", &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: 1}}, false},
		{"zero default allowed", &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: 0}}, false},
		{"negative default rejected", &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: -1}}, true},
		{"negative volume rejected", &LowSpaceConfig{
			Volumes: map[string]*LowSpaceThreshold{"v": {Bytes: -5}},
		}, true},
		{"empty uuid rejected", &LowSpaceConfig{
			Volumes: map[string]*LowSpaceThreshold{"": {Bytes: 1}},
		}, true},
		{"disabled entries may carry bytes", &LowSpaceConfig{
			Volumes: map[string]*LowSpaceThreshold{"v": {Bytes: 9, Disabled: true}},
		}, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("validate() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestLowSpaceConfigRejectedByMutation(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	_, err := MutatePath(regPath, func(r *Registry) error {
		r.LowSpace = &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: -1}}
		return nil
	})
	if err == nil {
		t.Fatal("MutatePath accepted a negative low-space threshold")
	}

	// The rejected mutation must not have been persisted: a fresh load sees
	// the previous state.
	loaded, err := loadFromPath(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.LowSpace != nil {
		t.Fatalf("rejected config was persisted: %+v", loaded.LowSpace)
	}
	if len(loaded.Entries) != 1 {
		t.Fatalf("entries = %d, want 1 (previous state intact)", len(loaded.Entries))
	}
}

func TestLowSpaceConfigPersistsAtomically(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	reg, err := MutatePath(regPath, func(r *Registry) error {
		r.LowSpace = &LowSpaceConfig{
			Default: &LowSpaceThreshold{Bytes: 2048},
			Volumes: map[string]*LowSpaceThreshold{"vol-1": {Bytes: 64, Disabled: true}},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reg.EffectiveLowSpace("vol-1").Disabled != true {
		t.Fatal("in-memory result lost the per-volume override")
	}

	loaded, err := loadFromPath(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.LowSpace == nil || loaded.LowSpace.Default == nil || loaded.LowSpace.Default.Bytes != 2048 {
		t.Fatalf("persisted registry lost the low-space config: %+v", loaded.LowSpace)
	}
}

func TestRegistryWithoutLowSpaceLoadsUnchanged(t *testing.T) {
	// A registry written by an older build has no low_space key at all.
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/old")))

	loaded, err := loadFromPath(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.LowSpace != nil {
		t.Fatalf("expected nil LowSpace, got %+v", loaded.LowSpace)
	}
	if got := loaded.EffectiveLowSpace("any"); got.Bytes != DefaultLowSpaceBytes || got.Disabled {
		t.Fatalf("old registry threshold = %+v, want package default", got)
	}
}

func TestToggleLowSpaceCycle(t *testing.T) {
	t.Run("disable then re-enable follows default again", func(t *testing.T) {
		r := freshReg()
		if err := r.ToggleLowSpace("vol-1"); err != nil {
			t.Fatal(err)
		}
		if got := r.EffectiveLowSpace("vol-1"); !got.Disabled {
			t.Fatalf("after toggle: %+v, want disabled", got)
		}
		if err := r.ToggleLowSpace("vol-1"); err != nil {
			t.Fatal(err)
		}
		got := r.EffectiveLowSpace("vol-1")
		if got.Disabled || got.Bytes != DefaultLowSpaceBytes {
			t.Fatalf("after second toggle: %+v, want default enabled", got)
		}
		if _, ok := r.LowSpace.Volumes["vol-1"]; ok {
			t.Fatal("re-enabled volume should have no per-volume entry")
		}
	})

	t.Run("enabled volume records the effective threshold", func(t *testing.T) {
		r := freshReg()
		r.LowSpace = &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: 4096}}
		if err := r.ToggleLowSpace("vol-1"); err != nil {
			t.Fatal(err)
		}
		entry := r.LowSpace.Volumes["vol-1"]
		if entry == nil || !entry.Disabled || entry.Bytes != 4096 {
			t.Fatalf("toggle entry = %+v, want disabled at the effective 4096", entry)
		}
	})

	t.Run("custom enabled entry is disabled keeping its bytes", func(t *testing.T) {
		r := freshReg()
		r.LowSpace = &LowSpaceConfig{
			Volumes: map[string]*LowSpaceThreshold{"vol-1": {Bytes: 99}},
		}
		if err := r.ToggleLowSpace("vol-1"); err != nil {
			t.Fatal(err)
		}
		entry := r.LowSpace.Volumes["vol-1"]
		if entry == nil || !entry.Disabled || entry.Bytes != 99 {
			t.Fatalf("toggle entry = %+v, want disabled keeping bytes 99", entry)
		}
	})

	t.Run("disabled global default can be opted into per volume", func(t *testing.T) {
		r := freshReg()
		r.LowSpace = &LowSpaceConfig{Default: &LowSpaceThreshold{Bytes: 4096, Disabled: true}}
		if err := r.ToggleLowSpace("vol-1"); err != nil {
			t.Fatal(err)
		}
		got := r.EffectiveLowSpace("vol-1")
		if got.Disabled || got.Bytes != 4096 {
			t.Fatalf("opt-in volume = %+v, want enabled at 4096", got)
		}
	})

	t.Run("empty uuid refused", func(t *testing.T) {
		r := freshReg()
		if err := r.ToggleLowSpace(""); err == nil {
			t.Fatal("ToggleLowSpace accepted an empty UUID")
		}
	})

	t.Run("persists through a transaction", func(t *testing.T) {
		regPath := tempRegPath(t)
		writeRegFile(t, regPath, freshReg())
		if _, err := MutatePath(regPath, func(r *Registry) error {
			return r.ToggleLowSpace("vol-1")
		}); err != nil {
			t.Fatal(err)
		}
		loaded, err := loadFromPath(regPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := loaded.EffectiveLowSpace("vol-1"); !got.Disabled {
			t.Fatalf("persisted threshold = %+v, want disabled", got)
		}
		if _, err := os.Stat(regPath + ".lock"); err != nil {
			t.Fatalf("transaction lock file missing: %v", err)
		}
	})
}

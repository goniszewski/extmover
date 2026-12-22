package registry

import "fmt"

// DefaultLowSpaceBytes is the conservative warning threshold applied to
// every known destination volume when the registry carries no low-space
// configuration: warn once free space drops below 1 GiB. It is deliberately
// not a refusal — moves past the threshold still run.
const DefaultLowSpaceBytes int64 = 1 << 30 // 1 GiB

// LowSpaceThreshold is one volume's low-space warning configuration. The
// warning fires when the volume's free space (before a move) or its
// projected free space after the move drops below Bytes. Disabled=true
// turns the warning off regardless of Bytes.
type LowSpaceThreshold struct {
	Bytes    int64 `json:"bytes"`
	Disabled bool  `json:"disabled,omitempty"`
}

// LowSpaceConfig holds the low-space warning settings in the registry.
// Default applies to every known destination volume; Volumes overrides the
// default per volume UUID (an explicit per-volume entry always wins, so a
// volume can opt out of a disabled global default or vice versa). Older
// registries without this field keep working: it is additive and omitted
// until first configured.
type LowSpaceConfig struct {
	Default *LowSpaceThreshold            `json:"default,omitempty"`
	Volumes map[string]*LowSpaceThreshold `json:"volumes,omitempty"`
}

// validate rejects structurally invalid settings before they are persisted.
// Bytes must not be negative; Disabled entries may carry any non-negative
// Bytes (it is kept for reference but has no effect while disabled).
func (c *LowSpaceConfig) validate() error {
	if c == nil {
		return nil
	}
	if c.Default != nil && c.Default.Bytes < 0 {
		return fmt.Errorf("low_space default: bytes must not be negative (got %d)", c.Default.Bytes)
	}
	for uuid, t := range c.Volumes {
		if uuid == "" {
			return fmt.Errorf("low_space volumes: empty volume UUID")
		}
		if t.Bytes < 0 {
			return fmt.Errorf("low_space volume %s: bytes must not be negative (got %d)", uuid, t.Bytes)
		}
	}
	return nil
}

// EffectiveLowSpace resolves the warning configuration for the volume with
// the given UUID: the per-volume entry when present, otherwise the global
// default, otherwise the package default (enabled at DefaultLowSpaceBytes).
// A nil registry resolves to the package default, so read paths never need
// a nil check.
func (r *Registry) EffectiveLowSpace(uuid string) LowSpaceThreshold {
	if r != nil && r.LowSpace != nil {
		if t, ok := r.LowSpace.Volumes[uuid]; ok {
			return *t
		}
		if r.LowSpace.Default != nil {
			return *r.LowSpace.Default
		}
	}
	return LowSpaceThreshold{Bytes: DefaultLowSpaceBytes}
}

// ToggleLowSpace flips the low-space warning for one volume between its
// effective default behavior and the explicit opposite, inside the caller's
// registry transaction. The resulting configuration is validated before it
// is persisted; the registry is left unmodified on a validation error.
//
// A volume with no per-volume entry gets one recording the threshold
// currently in effect, flipped. A disabled per-volume entry is removed
// entirely (the volume follows the default again); an enabled custom entry
// is disabled but keeps its recorded Bytes. Mutators run inside
// registry.Mutate, so the change is persisted atomically.
func (r *Registry) ToggleLowSpace(uuid string) error {
	if uuid == "" {
		return fmt.Errorf("toggle low-space warning: empty volume UUID")
	}
	effBytes, effDisabled := func() (int64, bool) {
		t := r.EffectiveLowSpace(uuid)
		return t.Bytes, t.Disabled
	}()
	if r.LowSpace == nil {
		r.LowSpace = &LowSpaceConfig{}
	}
	if t, ok := r.LowSpace.Volumes[uuid]; ok {
		if t.Disabled {
			delete(r.LowSpace.Volumes, uuid)
		} else {
			t.Disabled = true
		}
	} else {
		if r.LowSpace.Volumes == nil {
			r.LowSpace.Volumes = map[string]*LowSpaceThreshold{}
		}
		r.LowSpace.Volumes[uuid] = &LowSpaceThreshold{Bytes: effBytes, Disabled: !effDisabled}
	}
	return r.LowSpace.validate()
}

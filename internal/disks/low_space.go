package disks

// SpaceLevel is the low-space warning state of a destination volume. The
// zero value is the healthy state so unconfigured volumes classify as
// normal.
type SpaceLevel int

const (
	SpaceNormal SpaceLevel = iota
	SpaceWarning
	SpaceDisabled
	SpaceUnknown
)

func (l SpaceLevel) String() string {
	switch l {
	case SpaceNormal:
		return "ok"
	case SpaceWarning:
		return "low"
	case SpaceDisabled:
		return "off"
	case SpaceUnknown:
		return "unknown"
	}
	return "unknown"
}

// ClassifySpace maps a volume's reported capacity onto its warning state
// against an effective threshold (registry.EffectiveLowSpace). A volume with
// no usable capacity reading — unmounted (nil), or a statfs failure
// reported as zero total — classifies as unknown rather than as full, so a
// missing reading can never masquerade as "no space left". Disabled volumes
// never warn, even at zero free.
func ClassifySpace(v *Volume, threshold int64, disabled bool) SpaceLevel {
	if v == nil || v.TotalBytes <= 0 || v.FreeBytes < 0 {
		return SpaceUnknown
	}
	if disabled {
		return SpaceDisabled
	}
	if v.FreeBytes < threshold {
		return SpaceWarning
	}
	return SpaceNormal
}

// ProjectedFree returns the free space v would report after need more bytes
// are written to it, saturating at zero: the subtraction only runs when it
// cannot underflow, so a pathologically large size can never wrap into a
// huge positive value. A volume with no reading projects zero — callers
// classify first with ClassifySpace when the distinction matters.
func ProjectedFree(v *Volume, need int64) int64 {
	if v == nil || v.FreeBytes <= 0 {
		return 0
	}
	if need >= v.FreeBytes {
		return 0
	}
	return v.FreeBytes - need
}

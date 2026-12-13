package verify

import (
	"syscall"
	"time"
)

func changed(st *syscall.Stat_t) time.Time { return time.Unix(st.Ctimespec.Sec, st.Ctimespec.Nsec) }
func flags(st *syscall.Stat_t) uint32      { return st.Flags }

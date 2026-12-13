package verify

import (
	"syscall"
	"time"
)

func changed(st *syscall.Stat_t) time.Time { return time.Unix(st.Ctim.Sec, st.Ctim.Nsec) }
func flags(_ *syscall.Stat_t) uint32       { return 0 }

package main

import (
	"syscall"
	"time"
)

// cpuTime is the CPU time this process has used.
func cpuTime() time.Duration {
	var c, e, k, u syscall.Filetime
	p, _ := syscall.GetCurrentProcess()
	_ = syscall.GetProcessTimes(p, &c, &e, &k, &u)
	ticks := func(f syscall.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration(ticks(k)+ticks(u)) * 100
}

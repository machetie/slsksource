package serve

import (
	"syscall"
	"time"
)

type syscallRusage struct{ u time.Duration }

func rusage() syscallRusage {
	var r syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	return syscallRusage{time.Duration(r.Utime.Nano() + r.Stime.Nano())}
}
func (a syscallRusage) sub(b syscallRusage) time.Duration { return a.u - b.u }

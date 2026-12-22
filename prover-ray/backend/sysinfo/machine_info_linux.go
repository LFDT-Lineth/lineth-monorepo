//go:build linux

package sysinfo

import "golang.org/x/sys/unix"

func totalMemoryBytes() (uint64, bool) {
	var si unix.Sysinfo_t
	if err := unix.Sysinfo(&si); err != nil {
		return 0, false
	}
	return si.Totalram * uint64(si.Unit), true
}

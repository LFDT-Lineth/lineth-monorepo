//go:build !linux && !darwin

package sysinfo

func totalMemoryBytes() (uint64, bool) {
	return 0, false
}

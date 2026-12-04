//go:build linux

package backend

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// e2eResetPeakRSS resets the peak resident memory of the process.
func e2eResetPeakRSS() {
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0)
}

// e2ePeakRSSGB returns the peak resident memory of the process since the
// last reset, in GiB, or -1 if /proc cannot be read.
func e2ePeakRSSGB() float64 {
	kb, ok := e2eProcKB("/proc/self/status", "VmHWM:")
	if !ok {
		return -1
	}
	return kb / (1 << 20)
}

// e2eMaxRSSGB returns the peak resident memory of a finished process, in GiB.
func e2eMaxRSSGB(ps *os.ProcessState) float64 {
	if ps == nil {
		return -1
	}
	if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
		return float64(ru.Maxrss) / (1 << 20) // Maxrss is in kB on Linux
	}
	return -1
}

// e2eKilled tells whether a process was killed by SIGKILL.
func e2eKilled(err *exec.ExitError) bool {
	ws, ok := err.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// e2eMachine describes the machine.
func e2eMachine() string {
	cpu := "unknown CPU"
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.Lines(string(data)) {
			if v, ok := strings.CutPrefix(line, "model name"); ok {
				cpu = strings.TrimSpace(strings.TrimLeft(v, " \t:"))
				break
			}
		}
	}
	memGB := -1.0
	if kb, ok := e2eProcKB("/proc/meminfo", "MemTotal:"); ok {
		memGB = kb / (1 << 20)
	}
	machine := "Machine"
	// The instance type on EC2 (Nitro), e.g. c7a.48xlarge.
	if data, err := os.ReadFile("/sys/devices/virtual/dmi/id/product_name"); err == nil {
		if name := strings.TrimSpace(string(data)); name != "" {
			machine += " " + name
		}
	}
	return fmt.Sprintf("%s: %d CPUs (%s), %.0f GiB memory", machine, runtime.NumCPU(), cpu, memGB)
}

// e2eProcKB returns the value in kB of the line of the /proc file that starts
// with key.
func e2eProcKB(path, key string) (float64, bool) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: /proc file
	if err != nil {
		return 0, false
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key); ok {
			kb, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 64)
			return kb, err == nil
		}
	}
	return 0, false
}

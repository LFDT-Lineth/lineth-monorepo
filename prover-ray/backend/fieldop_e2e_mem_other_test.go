//go:build !linux

package backend

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// Peak memory is read from /proc, on Linux only: elsewhere these report -1, so
// that TestFieldOp_EndToEnd still runs (for a smoke test).

func e2eResetPeakRSS() {}

func e2ePeakRSSGB() float64 { return -1 }

func e2eMaxRSSGB(*os.ProcessState) float64 { return -1 }

func e2eKilled(*exec.ExitError) bool { return false }

func e2eMachine() string {
	return fmt.Sprintf("Machine: %d CPUs (%s/%s), memory not read", runtime.NumCPU(), runtime.GOOS, runtime.GOARCH)
}

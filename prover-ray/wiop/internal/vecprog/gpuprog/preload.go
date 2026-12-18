//go:build gpu

package gpuprog

import (
	"os"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		wiop.DevicePreload = func(cols [][]field.Element) (stash, release func()) {
			p := gpu.PreloadBase(cols)
			return p.Stash, p.Free
		}
	}
}

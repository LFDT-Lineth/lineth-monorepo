package wiop

import "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"

// DevicePreload, when set (the GPU prover), uploads the base columns cols to
// the device ahead of the prove that assigns them, and returns once they are
// there. The prove calls stash once it has assigned them, for the next commit
// to take them from the device; release frees them if the prove did not
// stash them.
var DevicePreload func(cols [][]field.Element) (stash, release func())

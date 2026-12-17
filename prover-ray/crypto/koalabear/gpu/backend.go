//go:build gpu

package gpu

/*
#include "kb.h"
#include "kbq.h"
*/
import "C"

import (
	"os"
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/sirupsen/logrus"
)

// With PROVER_ACCEL=gpu, every KoalaBear rate-2 commit of the process runs on
// the device (see [fri.SetCommitBackend]), and so do the DEEP combinations,
// the FRI folds and the layer commits of the opening.
func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		fri.SetCommitBackend(commitBackend)
		fri.SetDeepBackend(deepBackend)
		fri.SetFoldBackend(foldBackend)
		fri.SetLayerBackend(layerBackend{})
	}
}

var (
	backendMu sync.Mutex
	backendWS Workspace
)

// commitBackend commits witness on the device and keeps the codewords and the
// tree there: the opening reads the few nodes of its branches.
func commitBackend(witness fri.MultiSizeTable) (fri.CommitterState, bool) {
	backendMu.Lock()
	defer backendMu.Unlock()
	if _, err := backendWS.Commit(witness); err != nil {
		fillStashed()
		logrus.Warnf("[gpu commit] falling back to the CPU: %v", err)
		return fri.CommitterState{}, false
	}
	inj := backendWS.hostInjections(witness)
	nodesOff, nNodes := backendWS.nodesOff, 2*backendWS.numLeaves-1
	dc := backendWS.detach(len(witness))
	tree := fri.NewLazyTree(&devNodes{dc: dc, off: nodesOff, n: nNodes}, inj)
	return fri.CommitterState{EncodedTable: shapeOnly(witness), Tree: tree, Device: dc}, true
}

// state copies the last commit to the host as a [fri.CommitterState], for the
// tests to compare with the CPU's, in pooled memory as
// [fri.CommitterState.Release] expects: codewords (extension
// ones transposed to gnark's layout on the device), tree nodes, injections.
func (ws *Workspace) state(witness fri.MultiSizeTable) fri.CommitterState {
	enc := make(fri.MultiSizeTable, len(witness))
	for i := range witness {
		enc[i].Groups = witness[i].Groups
		enc[i].Base = make([][]field.Element, 0, len(witness[i].Base))
		enc[i].Ext = make([][]field.Ext, 0, len(witness[i].Ext))
	}
	maxN := 0
	for k := range ws.sizes {
		if ws.sizes[k].nExt > 0 {
			maxN = max(maxN, 2*ws.sizes[k].n)
		}
	}
	var aos Buf
	if maxN > 0 {
		aos = Alloc(6 * maxN)
		defer aos.Free()
	}
	syncStream(streamCompute)
	for k := range ws.sizes {
		s := &ws.sizes[k]
		N := 2 * s.n
		for c := range s.nBase {
			col := field.BasePool.Get(N)
			d2hSync(unsafe.Pointer(&col[0]), ws.dev, 4*(s.codeOff+c*N), 4*N)
			enc[s.i].Base = append(enc[s.i].Base, col)
		}
		for e := range s.nExt {
			planes := ws.dev.u32(s.codeOff + (s.nBase+6*e)*N)
			must(C.kb_planar_to_aos(planes, C.uint64_t(N), aos.u32(), C.uint32_t(N), streamCompute))
			col := field.ExtPool.Get(N)
			aos.DownloadExts(col[:N])
			enc[s.i].Ext = append(enc[s.i].Ext, col)
		}
	}
	nNodes := 2*ws.numLeaves - 1
	nodes := field.OctupletPool.Get(2 * ws.numLeaves)[:nNodes]
	d2hSync(unsafe.Pointer(&nodes[0]), ws.dev, 4*ws.nodesOff, 32*nNodes)
	levels := 0
	for L := ws.numLeaves; L > 1; L /= 2 {
		levels++
	}
	inj := make([][][]field.Octuplet, levels)
	bottom := len(witness) - 1
	for k := range ws.sizes {
		s := &ws.sizes[k]
		if s.i == bottom {
			continue
		}
		for _, g := range s.groups {
			d := make([]field.Octuplet, s.n)
			d2hSync(unsafe.Pointer(&d[0]), ws.dev, 4*g.digestOff, 32*s.n)
			inj[s.i] = append(inj[s.i], d)
		}
	}
	return fri.CommitterState{EncodedTable: enc, Tree: fri.NewTreeFromLevels(nodes, inj)}
}

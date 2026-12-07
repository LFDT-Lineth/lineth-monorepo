//go:build gpu

package gpu

/*
#include "kb.h"
#include "kbq.h"
*/
import "C"

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/sirupsen/logrus"
)

// With PROVER_ACCEL=gpu, every KoalaBear rate-2 commit of the process runs on
// the device (see [fri.SetCommitBackend]). PROVER_ACCEL_CHECK=1 also commits
// on the CPU and panics on any difference; PROVER_ACCEL_TIMING=1 logs the
// time of every commit.
func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		backendCheck = os.Getenv("PROVER_ACCEL_CHECK") != ""
		backendTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
		// Phase timings sync the device between phases: profiling only.
		backendPhases = os.Getenv("PROVER_ACCEL_PHASES") != ""
		backendResident = os.Getenv("PROVER_ACCEL_RESIDENT") != "0"
		fri.SetCommitBackend(commitBackend)
		fri.SetDeepBackend(timedDeepBackend, backendCheck)
		fri.SetFoldBackend(foldBackend)
		fri.SetLayerBackend(layerBackend{})
	}
}

var (
	backendMu     sync.Mutex
	backendWS     Workspace
	backendCheck  bool
	backendTiming bool
	backendPhases bool
	// backendResident keeps the codewords on the device (PROVER_ACCEL_RESIDENT
	// unset or not 0); otherwise they are copied back to the host.
	backendResident bool
)

func commitBackend(witness fri.MultiSizeTable) (fri.CommitterState, bool) {
	backendMu.Lock()
	defer backendMu.Unlock()
	start := time.Now()
	if backendCheck {
		fillStashed() // the CPU commit reads every host column
	}
	_, tm, err := backendWS.Commit(witness, Options{Pinned: true, Phased: backendPhases})
	if backendPhases && err == nil {
		logrus.Infof("[gpu commit phases] %v (spread %v, intt %v, ntt %v)", tm, tm.Spread, tm.INTT, tm.NTT)
	}
	if err != nil {
		fillStashed()
		logrus.Warnf("[gpu commit] falling back to the CPU: %v", err)
		return fri.CommitterState{}, false
	}
	back := time.Now()
	var st fri.CommitterState
	switch {
	case backendResident && backendCheck:
		// Compare everything with the CPU, then keep the device codewords
		// with the CPU's as the host copy that every row and DEEP
		// combination is checked against.
		full := backendWS.state(witness)
		want := cpuCommit(witness)
		checkState(want, full)
		for _, sized := range full.EncodedTable {
			for _, col := range sized.Base {
				field.BasePool.Put(col)
			}
			for _, col := range sized.Ext {
				field.ExtPool.Put(col)
			}
		}
		field.OctupletPool.Put(want.Tree.Nodes)
		dc := backendWS.detach(len(witness))
		dc.host = want.EncodedTable
		st = fri.CommitterState{EncodedTable: want.EncodedTable, Tree: full.Tree, Device: dc}
	case backendResident:
		// The tree stays in the arena too: the opening reads the few nodes
		// of its branches.
		inj := backendWS.hostInjections(witness)
		nodesOff, nNodes := backendWS.nodesOff, 2*backendWS.numLeaves-1
		dc := backendWS.detach(len(witness))
		tree := fri.NewLazyTree(&devNodes{dc: dc, off: nodesOff, n: nNodes}, inj)
		st = fri.CommitterState{EncodedTable: shapeOnly(witness), Tree: tree, Device: dc}
	default:
		st = backendWS.state(witness)
		if backendCheck {
			want := cpuCommit(witness)
			checkState(want, st)
			want.Release()
		}
	}
	if backendTiming {
		base, ext := 0, 0
		for i := range witness {
			base += len(witness[i].Base) << i
			ext += len(witness[i].Ext) << i
		}
		free, total := MemInfo()
		logrus.Infof("[gpu commit] base cells %d, ext cells %d: device %v (pack %v), state %v, total %v; device memory in use %.1f GiB",
			base, ext, tm.Total-tm.Pack, tm.Pack, time.Since(back), time.Since(start), float64(total-free)/(1<<30))
	}
	return st, true
}

func cpuCommit(witness fri.MultiSizeTable) fri.CommitterState {
	enc := make([]*fri.RSEncoder, len(witness))
	for i := range enc {
		e := fri.NewEncoder(uint64(2<<i), 1<<i)
		enc[i] = &e
	}
	return fri.CommitCPU(fri.MerkleHashKoalaBear, enc, witness)
}

func checkState(want, got fri.CommitterState) {
	for i := range want.EncodedTable {
		for k := range want.EncodedTable[i].Base {
			if !slices.Equal(want.EncodedTable[i].Base[k], got.EncodedTable[i].Base[k]) {
				panic(fmt.Sprintf("gpu: commit: size %d base codeword %d differs from the CPU's", i, k))
			}
		}
		for k := range want.EncodedTable[i].Ext {
			if !slices.Equal(want.EncodedTable[i].Ext[k], got.EncodedTable[i].Ext[k]) {
				panic(fmt.Sprintf("gpu: commit: size %d ext codeword %d differs from the CPU's", i, k))
			}
		}
	}
	if !slices.Equal(want.Tree.Nodes, got.Tree.Nodes) {
		panic("gpu: commit: tree nodes differ from the CPU's")
	}
	if len(want.Tree.Injections) != len(got.Tree.Injections) {
		panic("gpu: commit: injection levels differ from the CPU's")
	}
	for l := range want.Tree.Injections {
		if len(want.Tree.Injections[l]) != len(got.Tree.Injections[l]) {
			panic(fmt.Sprintf("gpu: commit: injections of level %d differ from the CPU's", l))
		}
		for g := range want.Tree.Injections[l] {
			if !slices.Equal(want.Tree.Injections[l][g], got.Tree.Injections[l][g]) {
				panic(fmt.Sprintf("gpu: commit: injection %d of level %d differs from the CPU's", g, l))
			}
		}
	}
}

// state copies the last commit to the host as a [fri.CommitterState], in
// pooled memory as [fri.CommitterState.Release] expects: codewords (extension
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

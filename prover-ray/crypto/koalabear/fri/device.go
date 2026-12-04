package fri

import (
	"math/bits"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// DeviceCodewords is the codewords of a commit kept by a [CommitBackend] in
// its own (device) memory instead of the host. A [CommitterState] with a
// non-nil Device may leave the columns of its EncodedTable nil (the table
// still gives the shape: column counts and groups); the prover then reads
// rows through Device and runs the DEEP combination through the backend
// installed with [SetDeepBackend]. Nothing of this reaches the proof: rows are
// copied values, as from the host table.
type DeviceCodewords interface {
	// CodewordLen is the length of the codewords of plaintext size
	// 2^sizeLog2.
	CodewordLen(sizeLog2 int) int
	// Row returns row of the codewords of size 2^sizeLog2, as openEncodedRow
	// does from a host table. It is safe for concurrent use.
	Row(sizeLog2, row int) RowOpening
	// Prefetch fetches rows ahead of [DeviceCodewords.Row] calls, rows[s]
	// listing those of size 2^s.
	Prefetch(rows [][]int)
	// Release frees the device memory.
	Release()
}

// DeviceColumn is one codeword of a [DeviceCodewords].
type DeviceColumn struct {
	Codewords DeviceCodewords
	SizeLog2  int
	IsExt     bool
	Index     int // the column's index among the base or the extension columns of its size
	Len       int
}

// DeepColumn is one column of a [DeepInput]: Base or Ext in host memory,
// or Device, or Device with a host copy.
type DeepColumn struct {
	AlphaPow field.Ext
	Base     []field.Element
	Ext      []field.Ext
	Device   *DeviceColumn
}

// DeepPoint is one claim point of a [DeepGroup], see [Level.EvalsAt].
type DeepPoint struct {
	Rot   int
	Scale field.Element
	Claim field.Ext // the group's combined claim
}

// DeepGroup is columns sharing one set of claim points.
type DeepGroup struct {
	Columns []DeepColumn
	Points  []DeepPoint
}

// DeepInput is one [Level.EvalsAt] call as plain data: for every position
// pos < N,
//
//	evals[pos] = AlphaTop·Running[pos]
//	           + Σ_g Σ_{z ∈ g} (G_g[pos] − Claim_z)·Scale_z·DenomBaseInv[(bitrev(pos) − Rot_z) mod N]
//	G_g[pos]   = Σ_{c ∈ g} AlphaPow_c·column_c[pos]
//
// with Running nil standing for zero.
//
// When DenomLazy is set, DenomBaseInv is nil and stands for
// 1/(DenomGen^e − DenomZeta), e < N, which the backend builds itself.
type DeepInput struct {
	N            int
	AlphaTop     field.Ext
	Running      []field.Ext
	DenomBaseInv []field.Ext
	DenomLazy    bool
	DenomGen     field.Element
	DenomZeta    field.Ext
	Groups       []DeepGroup
}

// DeepBackend computes the evaluations of in into a slice from
// field.ExtPool, or declines.
type DeepBackend func(in *DeepInput) ([]field.Ext, bool)

var (
	deepBackend DeepBackend
	deepCheck   bool
)

// SetDeepBackend installs b for the DEEP combinations of the process, once,
// from an init function, as [SetCommitBackend]. With check, every result of b
// is compared with the CPU's, when the columns have host copies, and a
// difference panics.
func SetDeepBackend(b DeepBackend, check bool) {
	if deepBackend != nil {
		panic("fri: SetDeepBackend called twice")
	}
	deepBackend, deepCheck = b, check
}

// EvalsAtCPU is [Level.EvalsAt] on the CPU, whatever backend is installed:
// the reference a [DeepBackend] is checked against. The level's columns must
// be in host memory.
func (l Level) EvalsAtCPU(alphaDeep field.Ext, running []field.Ext) []field.Ext {
	return l.evalsAt(alphaDeep, running, false)
}

// codewordSize is the length of the committed codewords of size 2^sizeLog2,
// or -1 when there are none.
func (st *CommitterState) codewordSize(sizeLog2 int) int {
	if st.EncodedTable[sizeLog2].NumRows() == 0 {
		return -1
	}
	if st.Device != nil {
		return st.Device.CodewordLen(sizeLog2)
	}
	return st.EncodedTable[sizeLog2].Size()
}

// row opens row of the committed codewords of size 2^sizeLog2.
func (st *CommitterState) row(sizeLog2, row int) RowOpening {
	if st.Device != nil {
		return st.Device.Row(sizeLog2, row)
	}
	return openEncodedRow(st.EncodedTable[sizeLog2], row)
}

// prefetchRows asks the device for every row the input openings of
// queryPositions read: at each size of codeword length L, the pair of rows
// above position q, (q / (codewordSize/L)) and its sibling, and every row of
// the small sizes revealed with the caps.
func (st *CommitterState) prefetchRows(logCodewordSize int, queryPositions []int) {
	if st.Device == nil {
		return
	}
	rows := make([][]int, len(st.EncodedTable))
	for s := range st.EncodedTable {
		L := st.codewordSize(s)
		if L <= 0 {
			continue
		}
		if L <= 1<<12 {
			for r := range L {
				rows[s] = append(rows[s], r)
			}
			continue
		}
		shift := logCodewordSize - bits.TrailingZeros(uint(L))
		seen := make(map[int]bool, 2*len(queryPositions))
		for _, q := range queryPositions {
			r := q >> shift
			for _, x := range [2]int{r, r ^ 1} {
				if !seen[x] {
					seen[x] = true
					rows[s] = append(rows[s], x)
				}
			}
		}
	}
	st.Device.Prefetch(rows)
}

// FoldBackend folds layer with alpha as foldLayerInternally does on the
// layer's domain of inverse generator genInv, into a slice of
// field.ExtPool, and with tree also returns the nodes of the Merkle tree of
// the folded layer as buildTreeExt lays them out (heap order, from
// field.OctupletPool), or declines.
type FoldBackend func(layer []field.Ext, alpha field.Ext, genInv field.Element, tree bool) (next []field.Ext, nodes []field.Octuplet, ok bool)

var foldBackend FoldBackend

// SetFoldBackend installs b for the FRI folds of the process, once, from an
// init function, as [SetCommitBackend]. The check flag of [SetDeepBackend]
// also applies to it.
func SetFoldBackend(b FoldBackend) {
	if foldBackend != nil {
		panic("fri: SetFoldBackend called twice")
	}
	foldBackend = b
}

// foldAndTree is foldLayerInternally, and with tree buildTreeExt of its
// result, through the fold backend when one takes it.
func foldAndTree(hash MerkleHash, layer []field.Ext, alpha field.Ext, domain *fft.Domain, tree bool) ([]field.Ext, *Tree) {
	if foldBackend != nil && hash == MerkleHashKoalaBear {
		if next, nodes, ok := foldBackend(layer, alpha, domain.GeneratorInv, tree); ok {
			var t *Tree
			if tree {
				t = &Tree{Nodes: nodes, Injections: make([][][]field.Octuplet, bits.TrailingZeros(uint(len(next)))), hash: hash}
			}
			if deepCheck {
				want := foldLayerInternally(layer, alpha, domain)
				if !slices.Equal(want, next) {
					panic("fri: the fold backend's layer differs from the CPU's")
				}
				if tree {
					wt := buildTreeExt(hash, want)
					if !slices.Equal(wt.Nodes, t.Nodes) {
						panic("fri: the fold backend's layer tree differs from the CPU's")
					}
					field.OctupletPool.Put(wt.Nodes)
				}
				field.ExtPool.Put(want)
			}
			return next, t
		}
	}
	next := foldLayerInternally(layer, alpha, domain)
	if !tree {
		return next, nil
	}
	return next, buildTreeExt(hash, next)
}

// DeviceLayer is a FRI layer (a DEEP combination or a folded layer) that a
// [LayerBackend] holds in its own (device) memory, so that the folds of the
// opening chain without bringing the layers to the host.
type DeviceLayer interface {
	// Len is the number of values.
	Len() int
	// Download returns a copy of the values in a slice of field.ExtPool.
	Download() []field.Ext
	// Release frees the layer.
	Release()
}

// DeviceTree is the Merkle tree of a folded layer kept by a [LayerBackend],
// as buildTreeExt builds it (no injections).
type DeviceTree interface {
	layerTree
	// Prefetch fetches, ahead of OpenBranchToDepth calls, the nodes of the
	// branches of the leaves idx down to depth.
	Prefetch(idx []int, depth int)
	// Nodes returns a copy of every node, in heap order (checks only).
	Nodes() []field.Octuplet
	// Release frees the tree.
	Release()
}

// LayerBackend computes the layers of the opening in its own memory: see
// [ProverState.Fold]. Either method may decline, and the prover then brings
// the layer to the host and runs the host path ([DeepBackend],
// [FoldBackend] or the CPU).
type LayerBackend interface {
	// Deep is the [DeepBackend] call of in (whose Running is nil) with the
	// running codeword running, nil for zero. It does not take running.
	Deep(in *DeepInput, running DeviceLayer) (DeviceLayer, bool)
	// Fold is the [FoldBackend] call of layer, with the tree when tree is
	// set. It does not take layer.
	Fold(layer DeviceLayer, alpha field.Ext, genInv field.Element, tree bool) (DeviceLayer, DeviceTree, bool)
}

var layerBackend LayerBackend

// SetLayerBackend installs b for the openings of the process, once, from an
// init function, as [SetCommitBackend]. The check flag of [SetDeepBackend]
// also applies to it.
func SetLayerBackend(b LayerBackend) {
	if layerBackend != nil {
		panic("fri: SetLayerBackend called twice")
	}
	layerBackend = b
}

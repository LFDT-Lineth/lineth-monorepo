package conglomeration

import (
	"fmt"
	"os"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration/gnarkwrap"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// Target is the verifier of a root proof. Each target has its own root
// program, compiled with the target's PCS configuration (see
// [RecursionMerger.NewRoot]).
type Target string

const (
	// TargetZig is verifier-ray, which a guest runs.
	TargetZig Target = "zig"
	// TargetGnark is the BN254 PLONK wrapper circuit (package gnarkwrap),
	// whose proof L1 reads.
	TargetGnark Target = "gnark"
)

// Profile is the PCS configuration of a conglomeration tree: of the shard
// system under it, of the leaf and internal programs, which share theirs, and
// of the root program of each target.
type Profile struct {
	Shard []compilers.Option
	Node  []compilers.Option
	Roots map[Target][]compilers.Option
}

// ProductionProfile is the profile of the production tree. The shard system
// is size-oblivious, as the in-machine verifier of its proofs needs. The node
// programs' query count keeps the root at 2^20 rows, which the gnark root
// needs for a blowup of 16: its wrapper circuit then fits under 2^28
// constraints (see issue #4678, and TestRootGnark_SmallRoot).
func ProductionProfile() Profile {
	return Profile{
		Shard: []compilers.Option{compilers.ConfigurePCS(pcs.WithSizeOblivious())},
		Node:  []compilers.Option{compilers.ConfigurePCS(pcs.WithRSBlowup(4), pcs.WithFRINumQueries(115))},
		Roots: map[Target][]compilers.Option{
			TargetZig: {compilers.ConfigurePCS(pcs.WithColumnElision(), pcs.WithOptimalMerkleCap())},
			TargetGnark: {compilers.ConfigurePCS(
				pcs.WithMerkleHash(fri.MerkleHashBNPacked), pcs.WithRSBlowup(16), pcs.WithFRINumQueries(58),
			)},
		},
	}
}

// Tree is a conglomeration tree on the in-machine verifier (verifier.New):
// the merger of a shard system and the root of each target it was built for.
type Tree struct {
	Merger *RecursionMerger
	Roots  map[Target]*RecursionRoot
}

// NewTree compiles the tree over sys, a shard system compiled with p.Shard,
// with the root of each of targets.
func NewTree(sys *wiop.System, p Profile, targets ...Target) (*Tree, error) {
	merger, err := NewRecursionMerger(sys, verifier.New, p.Node...)
	if err != nil {
		return nil, err
	}
	t := &Tree{Merger: merger, Roots: map[Target]*RecursionRoot{}}
	for _, target := range targets {
		opts, ok := p.Roots[target]
		if !ok {
			return nil, fmt.Errorf("the profile has no root for the %s verifier", target)
		}
		if t.Roots[target], err = merger.NewRoot(opts...); err != nil {
			return nil, fmt.Errorf("the root of the %s verifier: %w", target, err)
		}
	}
	return t, nil
}

// root returns the root of a target the tree was built for.
func (t *Tree) root(target Target) (*RecursionRoot, error) {
	root, ok := t.Roots[target]
	if !ok {
		return nil, fmt.Errorf("the tree has no root for the %s verifier", target)
	}
	return root, nil
}

// WriteZigVerifier writes to path the Zig source of the zig root's system,
// which verifier-ray is built with to verify the root proofs. generatedBy
// names the tool in the file's header.
func (t *Tree) WriteZigVerifier(path, generatedBy string) error {
	root, err := t.root(TargetZig)
	if err != nil {
		return err
	}
	src, err := zig.EmitSystem(root.System(), generatedBy)
	if err != nil {
		return err
	}
	return os.WriteFile(path, src, 0o600)
}

// SetupGnarkWrapper sets the wrapper circuit of the gnark root up on srs and
// writes its keys and its Solidity verifier to dir.
func (t *Tree) SetupGnarkWrapper(dir string, srs gnarkwrap.SRS) error {
	root, err := t.root(TargetGnark)
	if err != nil {
		return err
	}
	w, err := gnarkwrap.Setup(root.System(), srs)
	if err != nil {
		return err
	}
	return w.WriteTo(dir)
}

// LoadGnarkWrapper loads the wrapper of the gnark root with the keys
// [Tree.SetupGnarkWrapper] wrote to dir.
func (t *Tree) LoadGnarkWrapper(dir string) (*gnarkwrap.Wrapper, error) {
	root, err := t.root(TargetGnark)
	if err != nil {
		return nil, err
	}
	return gnarkwrap.Load(root.System(), dir)
}

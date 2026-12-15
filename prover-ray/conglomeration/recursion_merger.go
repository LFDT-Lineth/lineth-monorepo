package conglomeration

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
)

// roles is how a node combines each public input of a RISCV-ZKC shard proof.
var roles = map[wiop.PublicInputTag]node.Op{
	messagebus.PublicInputTag:            node.OpMul,
	risc5.ProgramVKPI:                    node.OpEqual,
	risc5.GuestPublicOutputsPI:           node.OpEqual,
	risc5.SharedRandomnessPI:             node.OpSeed,
	risc5.SharedRandomnessContributionPI: node.OpAdd,
}

// RecursionMerger is the [Merger] proving the merges with the recursion
// machine's leaf and internal node programs (package recursionguests/node,
// which describes the programs and the key box), and the root programs over
// them, one [RecursionRoot] per target verifier. It is the host side of a
// merge: it picks the program by the children's kind, checks their coverage,
// shape and agreement, and proves with the program, whose checks a violation
// fails at verification. The programs verify the children with the in-machine
// verifier the caller chooses: verifier.New in production, the wiop verifier
// in the machine's instructions, or verifiertest.NewMock in dev and test,
// under which the merger is not sound.
//
// Merge is safe for concurrent use, as [Reducer] requires.
type RecursionMerger struct {
	sys            *wiop.System // the shard system, for its public-input layout
	arities        profile.Arities
	shard          node.Layout // the layout of a shard proof
	newVerifier    verifier.Constructor
	leaf, internal *node.Program
}

// NewRecursionMerger compiles the leaf and internal programs for the
// public-input layout of sys, a compiled RISCV-ZKC system (see
// risc5.CheckPublicInputs), with the child arities of arities, verifying their
// children with the verifiers newVerifier returns. With verifier.New, sys must
// be compiled with a size-oblivious PCS (pcs.WithSizeOblivious), as the full
// mode of package backend compiles it: the leaf program then has the internal
// one's chips. Both programs are compiled with opts, on top of the
// size-obliviousness the in-machine verifier of their proofs needs, so that
// they share their PCS parameters. The root programs are compiled apart, by
// [RecursionMerger.NewRoot].
func NewRecursionMerger(
	sys *wiop.System, arities profile.Arities, newVerifier verifier.Constructor, opts ...compilers.Option,
) (*RecursionMerger, error) {
	if err := arities.Validate(); err != nil {
		return nil, fmt.Errorf("conglomeration: invalid arities: %w", err)
	}
	shard, err := node.LayoutOf(sys, roles)
	if err != nil {
		return nil, err
	}
	m := &RecursionMerger{sys: sys, arities: arities, shard: shard, newVerifier: newVerifier}
	if m.leaf, err = node.NewLeaf(arities.Leaf, shard, sys, newVerifier, opts...); err != nil {
		return nil, fmt.Errorf("leaf program: %w", err)
	}
	if m.internal, err = node.NewInternal(arities.Internal, shard, m.leaf, newVerifier, opts...); err != nil {
		return nil, fmt.Errorf("internal program: %w", err)
	}
	return m, nil
}

// Arities implements [Merger].
func (m *RecursionMerger) Arities() profile.Arities { return m.arities }

// RecursionRoot is the [Finalizer] of a [RecursionMerger]'s tree, proving the
// root merge with a root program over the merger's leaf and internal
// programs. Its proof is verified by an external target verifier, the Zig or
// gnark verifier of [RecursionRoot.System], whose PCS configuration the root
// is compiled with.
type RecursionRoot struct {
	merger *RecursionMerger
	root   *node.Program
}

// NewRoot compiles a root program over m's leaf and internal programs with
// opts alone, not size-oblivious, as the options of the target verifier of
// its proofs: e.g. column elision and a Merkle cap for the Zig verifier, or
// the BNPacked Merkle hash for a gnark BN254 verifier (see package
// recursionguests/node). The roots of several targets share m's programs.
func (m *RecursionMerger) NewRoot(opts ...compilers.Option) (*RecursionRoot, error) {
	root, err := node.NewRoot(m.arities.Root, m.shard, m.leaf, m.internal, m.newVerifier, opts...)
	if err != nil {
		return nil, fmt.Errorf("root program: %w", err)
	}
	return &RecursionRoot{merger: m, root: root}, nil
}

// System returns the compiled system of the root program: the system a root
// proof from [RecursionRoot.Finalize] is verified against, by
// [RecursionRoot.Verify] or by the target verifier.
func (r *RecursionRoot) System() *wiop.System { return r.root.Sys }

// Merge implements [Merger].
func (m *RecursionMerger) Merge(children []Node) (Node, error) {
	if err := checkChildren(children, m.arities); err != nil {
		return Node{}, err
	}
	program := m.leaf
	if children[0].Kind == Merged {
		program = m.internal
	}
	inputs, coverage, err := m.children(children)
	if err != nil {
		return Node{}, err
	}
	proof, pub, err := program.ProveChildren(m.internal.Key(), inputs...)
	if err != nil {
		return Node{}, fmt.Errorf("merging nodes %v: %w", coverage, err)
	}
	return Node{Kind: Merged, Coverage: coverage, Proof: proof, Pub: pub}, nil
}

// children lays the children of a merge out for a node program, checking
// their shapes, that their coverages are disjoint and that they agree on the
// propagated values, and returns the union of their coverage.
func (m *RecursionMerger) children(children []Node) ([]node.Child, []uint, error) {
	first := children[0]
	coverage := first.Coverage
	inputs := make([]node.Child, len(children))
	for c, child := range children {
		var err error
		if inputs[c], err = m.child(child); err != nil {
			return nil, nil, err
		}
		if c > 0 {
			if coverage, err = mergeCoverage(coverage, child.Coverage); err != nil {
				return nil, nil, err
			}
			if err := m.checkAgree(first, child); err != nil {
				return nil, nil, err
			}
		}
	}
	return inputs, coverage, nil
}

// child checks the shape of a node's public inputs, the shard layout for a
// shard proof and the node layout for a merged node, and lays it out as a
// child: a merged node whose key box is empty is a leaf node, one carrying
// the internal program's box an internal node; any other box is foreign.
func (m *RecursionMerger) child(n Node) (node.Child, error) {
	want := len(m.shard)
	if n.Kind == Merged {
		want = len(m.internal.Layout)
	}
	if len(n.Pub) != want {
		return node.Child{}, fmt.Errorf("node %v has %d public inputs, want %d", n.Coverage, len(n.Pub), want)
	}
	if n.Kind != Merged {
		return node.Child{Proof: n.Proof, Pub: n.Pub}, nil
	}
	box, err := node.KeyBoxOf(n.Pub)
	if err != nil {
		return node.Child{}, fmt.Errorf("node %v: %w", n.Coverage, err)
	}
	switch box {
	case field.Octuplet{}:
		return node.Child{Proof: n.Proof, Pub: n.Pub, Leaf: true}, nil
	case m.internal.KeyBox():
		return node.Child{Proof: n.Proof, Pub: n.Pub}, nil
	}
	return node.Child{}, fmt.Errorf("node %v carries a foreign key box %v", n.Coverage, box)
}

// checkAgree names the first propagated public input a and b differ on, so
// that a disagreement is reported before a proof is attempted.
func (m *RecursionMerger) checkAgree(a, b Node) error {
	for pos, role := range m.shard {
		if role.Op != node.OpEqual && role.Op != node.OpSeed {
			continue
		}
		if diff := a.Pub[pos].Sub(b.Pub[pos]); !diff.IsZero() {
			return fmt.Errorf("nodes %v and %v have different %s_%d", a.Coverage, b.Coverage, role.Tag, role.Index)
		}
	}
	return nil
}

// Finalize implements [Finalizer].
func (r *RecursionRoot) Finalize(children []Node, numShards uint) (Node, error) {
	if err := checkRoot(children, r.merger.arities.Root); err != nil {
		return Node{}, err
	}

	m := r.merger
	inputs, coverage, err := m.children(children)
	if err != nil {
		return Node{}, err
	}
	if err := checkCoverageComplete(coverage, numShards); err != nil {
		return Node{}, err
	}
	// Named before the root program rejects them at verification, as
	// checkAgree does for a disagreement.
	pubs := make([]wiop.PublicInput, len(children))
	for c, child := range children {
		pubs[c] = child.Pub
	}
	if err := checkBusBalanced(m.sys, pubs...); err != nil {
		return Node{}, err
	}
	if err := checkSeedDerived(m.sys, pubs...); err != nil {
		return Node{}, err
	}
	proof, pub, err := r.root.ProveChildren(m.internal.Key(), inputs...)
	if err != nil {
		return Node{}, fmt.Errorf("finalizing the root: %w", err)
	}
	return Node{Kind: Merged, Coverage: coverage, Proof: proof, Pub: pub}, nil
}

// Verify verifies the proof of a root returned by [RecursionRoot.Finalize].
func (r *RecursionRoot) Verify(root Node) error {
	return r.root.Verify(root.Proof, root.Pub)
}

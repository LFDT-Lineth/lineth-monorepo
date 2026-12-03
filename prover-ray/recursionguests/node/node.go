// Package node builds, on the recursion machine, a node of the conglomeration
// tree: a program that verifies the proofs of up to [Arity] children
// ([LeafArity] shard proofs for a leaf program, [RootArity] nodes for a root
// program) and combines their public inputs. It checks that the children agree on the
// values every shard shares (the program VK, the guest output, the shared
// randomness seed), multiplies their message-bus products, adds their shared
// randomness contributions, and exposes the result as its own public inputs
// under the children's tags, in the children's order, followed by the node's
// key box (see below), so a node proof has the public-input layout of a shard
// proof plus the key box.
//
// A program is the in-circuit layer of one merge step of the conglomeration
// tree. The host side of a merge, which picks the program by the children's
// kind, checks their coverage and shape and proves with the program, is a
// conglomeration.Merger (see conglomeration.RecursionMerger).
//
// Three programs make the tree, one per role, so that one program key (the
// verification key of a program, [Program.Key]) serves every merge of a role
// whatever the depth of the tree. The root program is the internal program
// plus the root checks: every bus product is one, the key box is the internal
// program's and the shared randomness seed is the digest of the
// contributions. Each program knows the child key, the key a child's proof is
// verified under, of each child it accepts:
//
//	program   child          child key               known as
//	leaf      shard proof    shard system's key      a constant
//	internal  leaf node      leaf program's key      a constant
//	internal  internal node  internal program's key  an input, named by the key box
//	root      leaf node      leaf program's key      a constant
//	root      internal node  internal program's key  a constant
//
// A key is a setup commitment: the Merkle root of the setup columns, which
// does not hold the heights of the chips as values, while the leaf and
// internal programs differ in them. A node child is therefore verified under
// its program's key and the log heights of its program's chips, which follow
// the route the key follows.
//
// Neither key is the guest program VK (risc5.ProgramVKPI), a public input of
// a shard proof naming the guest binary the zkVM ran: it is propagated like
// any other value shared by the shards and plays no part in verification
// here.
//
// Every child key is a constant of the program, compiled after the child's,
// but one: the internal program verifying a node of itself, whose child key
// is its own program key, which it cannot hold as a constant since the key
// commits to the program. The key box, [KeyPI], exists for that one case: it
// holds the digest of a key and heights, not the key itself. The internal
// program takes the key and the heights as inputs, publishes their digest as
// its key box, a claim it cannot check, and demands that every node child
// carries the same box, so the value propagates unchanged to the root, which
// pins it once to the internal program's ([Program.KeyBox]). A bogus key or
// height used anywhere in the tree would be in the box the root sees. A leaf
// node's box is empty: a leaf has no node child.
//
// A program has one slot per child it can take, each with an
// active flag, one verifier and the cells of one child's proof, so that one
// program serves every merge of 1 to that many children. An inactive slot
// holds a copy of the first child, whose
// proof the verifier checks as any other, so that the verifier needs no gate;
// its values are left out of the node's. The internal and root programs use a
// slot's verifier for both kinds of child and select the child key and
// heights with a per-child leaf flag. The leaf and internal programs must then
// have the same chips and columns, which [NewInternal] checks; they are
// compiled size-oblivious, so that their heights may differ (see package
// recursion/verifier, and issue #4405 for a leaf program much larger than the
// internal one).
//
// The root program is not verified by the in-machine verifier but by an
// external target verifier, so it is not compiled size-oblivious: it takes
// only the caller's compiler options, which pick its target, e.g. column
// elision and a Merkle cap for the Zig verifier, or the BNPacked Merkle hash
// for a gnark BN254 verifier. The options size-obliviousness excludes, see
// pcs.WithSizeOblivious, are then allowed at the root only. Several roots, one
// per target, can be built over the same leaf and internal programs.
//
// A root proof is no child of a node, so the root exposes the statement only
// ([Layout.Statement]): the values every shard agrees on, the guest output
// and the program VK. The bus products, the seed and the key box are checked
// by the root program and are not public.
//
// A program verifies each child's proof with the in-machine verifier (package
// recursion/verifier) under the child key and folds the public inputs
// the verifier yields, so a child's values enter the node only through its
// verified proof. The caller chooses the verifier with a verifier.Constructor:
// verifier.New in production, which fails until the wiop verifier is written
// in the machine's instructions, and verifiertest.NewMock in tests.
//
// No program bounds how many times a child appears under a node, nor the
// depth of the tree: see issue #4491.
package node

import (
	"errors"
	"fmt"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// Arity is the number of children of an internal program: the most node
// proofs one node of the conglomeration tree merges.
const Arity = 6

// RootArity is the number of children of a root program: the most node
// proofs the root merge takes. It is set apart from [Arity]: the root's size
// is bounded by its target verifier, not by the tree. One child makes the
// smallest root: the root checks over a single node proof.
const RootArity = 1

// LeafArity is the number of children of a leaf program: the most shard
// proofs one leaf node merges. It is smaller than [Arity]: verifying a shard
// proof in the machine costs several times verifying a node proof, and a
// program's chips are capped at wiop.ColumnSizeMaxSupported rows (see issue
// #4405).
const LeafArity = 3

// numSlots returns the number of children of a program of a kind.
func numSlots(kind Kind) int {
	switch kind {
	case Leaf:
		return LeafArity
	case Root:
		return RootArity
	}
	return Arity
}

// KeyPI is the tag of the key box of a node proof, its last [NumKey] base
// public inputs KeyPI_0 … KeyPI_7: the digest of the program key and chip
// heights the node accepts its node children under (see the package doc).
// Zero for a leaf node, the internal program's box otherwise.
const KeyPI wiop.PublicInputTag = "NodeVerificationKey"

// NumKey is the number of limbs of the key box: a [field.Octuplet].
const NumKey = 8

// Op is how a node combines the children's values of a public-input role.
type Op int

const (
	OpMul   Op = iota // the product of the children's values: a message-bus product
	OpEqual           // the same on every child, propagated: the program VK, the guest output
	OpAdd             // the sum of the children's values: a limb of the shared randomness contribution
	OpSeed            // a limb of the shared randomness seed γ: propagated as OpEqual, checked at the root (see seedRoles)
	OpKey             // the key box: equal to the node's on a node child, empty on a leaf child
)

// Role is one public input of a child proof: its tag and index, whether it
// is an extension value, and how the node combines it.
type Role struct {
	Tag   wiop.PublicInputTag
	Index int
	Ext   bool
	Op    Op
}

// Layout is the public-input layout of a proof, one role per position: of a
// shard proof (see [LayoutOf]), of a node proof (see [Layout.WithKey]), or of
// a root proof (see [Layout.Statement]).
type Layout []Role

// LayoutOf returns the layout of the proofs of sys, giving the public inputs
// of each tag the op of ops. It fails on a public input whose tag is not in
// ops: every public input of a child must be combined somehow.
func LayoutOf(sys *wiop.System, ops map[wiop.PublicInputTag]Op) (Layout, error) {
	l := make(Layout, len(sys.PublicInputs))
	seen := make([]bool, len(l))
	for tag, op := range ops {
		for i := 0; ; i++ {
			cell, pos := sys.LookupPublicInputByTag(tag, i)
			if pos < 0 {
				break
			}
			l[pos] = Role{Tag: tag, Index: i, Ext: cell.IsExtension(), Op: op}
			seen[pos] = true
		}
	}
	for pos, ok := range seen {
		if !ok {
			tag, _ := wiop.PublicInputTagOf(sys.PublicInputs[pos])
			return nil, fmt.Errorf("node: public input %d (%s) has no role", pos, tag)
		}
	}
	if len(l) == 0 {
		return nil, errors.New("node: the system has no public input")
	}
	return l, nil
}

// WithKey returns the layout of a node proof over the shard layout l: l
// followed by the key box.
func (l Layout) WithKey() Layout {
	n := make(Layout, 0, len(l)+NumKey)
	n = append(n, l...)
	for i := range NumKey {
		n = append(n, Role{Tag: KeyPI, Index: i, Op: OpKey})
	}
	return n
}

// Statement returns the layout of a root proof over the shard layout l: its
// [OpEqual] roles, in l's order.
func (l Layout) Statement() Layout {
	var n Layout
	for _, role := range l {
		if role.Op == OpEqual {
			n = append(n, role)
		}
	}
	return n
}

// KeyBoxOf returns the key box of a node proof: its last [NumKey] public
// inputs.
func KeyBoxOf(pub wiop.PublicInput) (field.Octuplet, error) {
	var key field.Octuplet
	if len(pub) < NumKey {
		return key, fmt.Errorf("node: %d public inputs, no key box", len(pub))
	}
	for i := range key {
		v := pub[len(pub)-NumKey+i]
		if !v.IsBase() {
			return key, fmt.Errorf("node: %s_%d is not a base field element", KeyPI, i)
		}
		key[i] = v.AsBase()
	}
	return key, nil
}

// seedRoles returns the positions of the OpSeed roles of l, the seed γ, and
// of its OpAdd roles, the contributions, both in index order. The root checks
// that γ is the digest of the contributions added over every shard, taken in
// index order, as multisethashing.ToSeed derives it, so a layout with OpSeed
// roles has [NumKey] of them and at least one OpAdd role, all base values. A
// layout without OpSeed roles has no seed check: both are nil.
func seedRoles(l Layout) (seed, contributions []int, err error) {
	for pos, role := range l {
		switch role.Op {
		case OpSeed:
			seed = append(seed, pos)
		case OpAdd:
			contributions = append(contributions, pos)
		}
	}
	if len(seed) == 0 {
		return nil, nil, nil
	}
	if len(seed) != NumKey {
		return nil, nil, fmt.Errorf("node: %d seed limbs, want %d", len(seed), NumKey)
	}
	if len(contributions) == 0 {
		return nil, nil, errors.New("node: a seed with no contribution to derive it from")
	}
	for _, positions := range [][]int{seed, contributions} {
		slices.SortFunc(positions, func(a, b int) int { return l[a].Index - l[b].Index })
		for i, pos := range positions {
			if l[pos].Ext {
				return nil, nil, fmt.Errorf("node: %s_%d is not a base value", l[pos].Tag, l[pos].Index)
			}
			if l[pos].Index != i {
				return nil, nil, fmt.Errorf("node: %s has no limb %d", l[pos].Tag, i)
			}
		}
	}
	return seed, contributions, nil
}

// Kind is the role of a node program in the tree: a property of the program,
// so each kind has its own program key.
type Kind int

const (
	Leaf     Kind = iota // merges shard proofs
	Internal             // merges node proofs
	Root                 // finalizes the tree: an internal node with the root checks
)

// Program is a compiled node program.
type Program struct {
	*recursion.Program
	Kind Kind
	// Layout is the layout of the program's public inputs: the node layout,
	// or the statement for a root.
	Layout Layout

	verifier verifier.Verifier
	// childSys is the system of the children verified under the constant
	// child key: the shard system for a leaf program, the leaf program's
	// for the others, whose node children are proofs of nodeSys, verified
	// under the key and heights of the key box instead: the internal
	// program's system.
	childSys, nodeSys *wiop.System
	numProofCells     int // the cells the verifier allocates for one child
}

// Child is one child of a node: its proof and public inputs and, for an
// internal or root program, whether it is a leaf node, whose key box is empty
// and whose proof is verified under the leaf program's key and heights rather
// than the ones the key box names. A leaf program ignores Leaf.
type Child struct {
	Proof wiop.Proof
	Pub   wiop.PublicInput
	Leaf  bool
}

// Key returns the program key, the verification key of the program: the
// setup commitment a proof of it is verified under, with the heights of its
// chips (verifier.LogHeights).
func (p *Program) Key() field.Octuplet { return p.Sys.PrecomputedCommitment }

// KeyBox returns the key box a node of the program publishes when its node
// children are verified under the internal program's key and heights: empty
// for a leaf program, otherwise the digest of that key's limbs followed by
// those log heights, as the internal program computes it from its inputs. A
// digest keeps the box at [NumKey] limbs whatever the number of chips. A root
// checks the box and does not publish it.
func (p *Program) KeyBox() field.Octuplet {
	if p.Kind == Leaf {
		return field.Octuplet{}
	}
	h := poseidon2.NewMDHasher()
	h.WriteElements(p.nodeSys.PrecomputedCommitment[:]...)
	for _, lg := range verifier.LogHeights(p.nodeSys) {
		h.WriteElements(field.NewElement(uint64(lg)))
	}
	return h.SumDigest()
}

// sameChips checks that two compiled programs have the same modules, each by
// name and number of columns, whatever their heights: one verifier taking the
// heights as data cannot verify the proofs of both otherwise.
func sameChips(a, b *wiop.System) error {
	if len(a.Modules) != len(b.Modules) {
		return fmt.Errorf("node: programs of %d and %d chips", len(a.Modules), len(b.Modules))
	}
	for k, mod := range a.Modules {
		if mod.Context.Path() != b.Modules[k].Context.Path() || len(mod.Columns) != len(b.Modules[k].Columns) {
			return fmt.Errorf("node: chip %d is %s (%d columns) in one program, %s (%d columns) in the other",
				k, mod.Context.Path(), len(mod.Columns), b.Modules[k].Context.Path(), len(b.Modules[k].Columns))
		}
	}
	return nil
}

// NewLeaf builds and compiles the leaf program of the shard layout l, the
// layout of shardSys, whose children are shard proofs: proofs of shardSys,
// verified under its key, with the verifier newVerifier returns.
func NewLeaf(
	l Layout, shardSys *wiop.System, newVerifier verifier.Constructor, opts ...compilers.Option,
) (*Program, error) {
	if shardSys == nil {
		return nil, errors.New("node: no shard system")
	}
	return build(l, Leaf, newVerifier, shardSys, nil, opts...)
}

// NewInternal builds and compiles the internal program of the shard layout
// l over the leaf program, whose children are node proofs: a leaf child is
// verified under the leaf program's key and heights, a node child, a proof of
// the internal program itself, under the key and heights the program takes as
// inputs and names in its key box, with the verifier newVerifier returns. It
// fails if the two programs do not have the same chips and columns.
func NewInternal(
	l Layout, leaf *Program, newVerifier verifier.Constructor, opts ...compilers.Option,
) (*Program, error) {
	if leaf == nil || leaf.Kind != Leaf {
		return nil, errors.New("node: no leaf program")
	}
	p, err := build(l, Internal, newVerifier, leaf.Sys, nil, opts...)
	if err != nil {
		return nil, err
	}
	// The internal program verifies proofs of itself, with the verifier
	// built for the leaf program's.
	if err := sameChips(leaf.Sys, p.Sys); err != nil {
		return nil, err
	}
	p.nodeSys = p.Sys
	return p, nil
}

// NewRoot builds and compiles the root program of the shard layout l over
// the leaf and internal programs: the internal program, with the internal
// program's key and heights as constants, and checking every bus product is
// one and, when l has a seed, that it is the digest of the contributions. It
// verifies its children with the verifier newVerifier returns.
//
// Unlike the leaf and internal programs, the root is compiled with opts
// alone, not size-oblivious: its proof is verified by an external target
// verifier, never by the in-machine one, so opts may select that target's
// PCS configuration (see the package doc).
func NewRoot(
	l Layout, leaf, internal *Program, newVerifier verifier.Constructor, opts ...compilers.Option,
) (*Program, error) {
	if leaf == nil || leaf.Kind != Leaf {
		return nil, errors.New("node: no leaf program")
	}
	if internal == nil || internal.Kind != Internal {
		return nil, errors.New("node: no internal program")
	}
	p, err := build(l, Root, newVerifier, leaf.Sys, internal, opts...)
	if err != nil {
		return nil, err
	}
	p.nodeSys = internal.Sys
	return p, nil
}

// build builds the program of a kind over the verifier newVerifier returns
// for childSys, the system of the children verified under the constant child
// key, childSys's; internal is the internal program, for the root. Its
// inputs are laid out as [Program.Inputs] describes; the first child is
// always active, and an inactive child contributes the neutral value of every
// role. The leaf and internal programs are compiled size-oblivious followed by
// opts, the root with opts alone (see the package doc).
func build(
	l Layout, kind Kind, newVerifier verifier.Constructor,
	childSys *wiop.System, internal *Program, opts ...compilers.Option,
) (*Program, error) {
	if len(l) == 0 {
		return nil, errors.New("node: empty layout")
	}
	if newVerifier == nil {
		return nil, errors.New("node: no verifier")
	}
	v, err := newVerifier(childSys)
	if err != nil {
		return nil, fmt.Errorf("node: %w", err)
	}
	for _, role := range l {
		if role.Op == OpKey {
			return nil, errors.New("node: the shard layout has a key box")
		}
	}
	seed, contributions, err := seedRoles(l)
	if err != nil {
		return nil, err
	}
	child := l
	if kind != Leaf {
		child = l.WithKey()
	}
	m := &recursion.Machine{}
	one := m.Const(recursion.ScalarCell(field.One()))
	zero := m.Const(recursion.Cell{})

	// The key box (see the package doc). A node child is verified under a
	// key, vk, and the heights of its program's chips, nodeH: inputs of the
	// internal program, which publishes their digest as its box; constants
	// of the root, the internal program's, whose box it only checks. The root
	// keeps vk as an input, pinned to the constant. A leaf's box is empty.
	box, vk := zero, zero
	var leafH, nodeH []int
	if kind != Leaf {
		for _, lg := range verifier.LogHeights(childSys) {
			leafH = append(leafH, m.Const(recursion.ScalarCell(field.NewElement(uint64(lg)))))
		}
		vk = m.InputDigest()
	}
	switch kind {
	case Internal:
		items, kinds := []int{vk}, []int{recursion.KindDigest}
		for range leafH {
			h := m.InputScalar()
			nodeH = append(nodeH, h)
			items, kinds = append(items, h), append(kinds, recursion.KindScalar)
		}
		box = m.MDHash(m.Pack(items, kinds))
	case Root:
		verifier.AssertEqDigest(m, vk, m.Const(recursion.Cell(internal.Key())))
		for _, lg := range verifier.LogHeights(internal.Sys) {
			nodeH = append(nodeH, m.Const(recursion.ScalarCell(field.NewElement(uint64(lg)))))
		}
		box = m.Const(recursion.Cell(internal.KeyBox()))
	}
	limbs := make([]int, NumKey)
	for j := range limbs {
		limbs[j] = zero
		if kind != Leaf {
			limbs[j] = m.Lanes(box, j, recursion.KindScalar)
		}
	}

	// Each child's proof is verified under the child key: the constants of
	// the leaf program (or of the shard system, for a leaf) or, by the leaf
	// flag, the node key and heights.
	constKey := m.Const(recursion.Cell(childSys.PrecomputedCommitment))
	arity := numSlots(kind)
	active := make([]int, arity)
	leaf := make([]int, arity)
	values := make([][]int, arity)
	numProofCells := 0
	for c := range arity {
		active[c] = m.InputScalar()
		if kind != Leaf {
			leaf[c] = m.InputScalar()
		}
		key := verifier.Key{Root: constKey}
		if kind != Leaf {
			key.Root = m.Select(leaf[c], constKey, vk)
			key.Heights = make([]int, len(leafH))
			for k := range leafH {
				key.Heights[k] = m.Select(leaf[c], leafH[k], nodeH[k])
			}
		}
		before := m.NumInputs()
		if values[c], err = v.Define(m, key); err != nil {
			return nil, fmt.Errorf("node: %w", err)
		}
		if n := m.NumInputs() - before; c == 0 {
			numProofCells = n
		} else if n != numProofCells {
			return nil, fmt.Errorf("node: the verifier allocates %d cells for a child, then %d", numProofCells, n)
		}
		if len(values[c]) != len(child) {
			return nil, fmt.Errorf("node: the verifier yields %d public inputs, want %d", len(values[c]), len(child))
		}
	}
	m.AssertEqE6(active[0], one)

	// Fold every role over the children: an inactive child's value is
	// replaced by the role's neutral value, or compared with itself.
	results := make([]int, len(child))
	for pos, role := range child {
		acc := values[0][pos]
		for c := 1; c < arity; c++ {
			v := values[c][pos]
			switch role.Op {
			case OpEqual, OpSeed:
				m.AssertEqE6(m.Select(active[c], v, acc), acc)
			case OpMul:
				acc = m.Mul(acc, m.Select(active[c], v, one))
			case OpAdd:
				acc = m.Add(acc, m.Select(active[c], v, zero))
			case OpKey:
				// Checked below, for every child.
			default:
				return nil, fmt.Errorf("node: unknown op %d of %s_%d", role.Op, role.Tag, role.Index)
			}
		}
		if kind == Root && role.Op == OpMul {
			m.AssertEqE6(acc, one)
		}
		results[pos] = acc
	}

	// The seed rule of the root: γ is the digest of the contributions added
	// over every shard, as multisethashing.ToSeed derives it, ray's
	// Merkle–Damgård hash of the limbs in index order, which Pack and MDHash
	// reproduce. Its lanes are compared to the seed's limbs one by one.
	if kind == Root && len(seed) > 0 {
		items := make([]int, len(contributions))
		kinds := make([]int, len(contributions))
		for i, pos := range contributions {
			items[i], kinds[i] = results[pos], recursion.KindScalar
		}
		digest := m.MDHash(m.Pack(items, kinds))
		for j, pos := range seed {
			m.AssertEqE6(m.Lanes(digest, j, recursion.KindScalar), results[pos])
		}
	}

	// The key rule of an internal or root node: a node child carries the
	// node's key box, a leaf child an empty one.
	if kind != Leaf {
		for c := range arity {
			for j := range NumKey {
				v := values[c][len(l)+j]
				want := m.Select(leaf[c], zero, limbs[j])
				m.AssertEqE6(m.Select(active[c], want, v), v)
			}
		}
		for j := range NumKey {
			results[len(l)+j] = limbs[j]
		}
	}

	layout := l.WithKey()
	if kind == Root {
		layout = l.Statement()
	}
	for pos, role := range l {
		if !slices.Contains(layout, role) {
			continue
		}
		kind := recursion.KindScalar
		if role.Ext {
			kind = recursion.KindE6
		}
		m.Public(results[pos], kind, role.Tag, role.Index)
	}
	// The box as one digest cell gives KeyPI_0 … KeyPI_7, one per lane.
	if kind != Root {
		m.Public(box, recursion.KindDigest, KeyPI, 0)
	}

	// Size-oblivious, as the in-machine verifier of the leaf and internal
	// proofs is; the root's proof goes to an external verifier, whose
	// configuration is the caller's opts (see the package doc).
	if kind != Root {
		opts = append([]compilers.Option{compilers.ConfigurePCS(pcs.WithSizeOblivious())}, opts...)
	}
	rp, err := m.Compile(opts...)
	if err != nil {
		return nil, fmt.Errorf("node: %w", err)
	}
	p := &Program{Program: rp, Kind: kind, Layout: layout, verifier: v, childSys: childSys, numProofCells: numProofCells}
	return p, p.checkLayout()
}

// checkLayout checks that the compiled program exposes the layout: every
// role at its position, with its width.
func (p *Program) checkLayout() error {
	if n := len(p.Sys.PublicInputs); n != len(p.Layout) {
		return fmt.Errorf("node: %d public inputs, want %d", n, len(p.Layout))
	}
	for pos, role := range p.Layout {
		cell, got := p.Sys.LookupPublicInputByTag(role.Tag, role.Index)
		if got != pos {
			return fmt.Errorf("node: %s_%d is public input %d, want %d", role.Tag, role.Index, got, pos)
		}
		if cell.IsExtension() != role.Ext {
			return fmt.Errorf("node: %s_%d has the wrong width", role.Tag, role.Index)
		}
	}
	return nil
}

// Inputs lays key and the children, 1 to the program's number of slots,
// out as the program's input cells:
//
//   - key, the internal program's key, which node children are verified
//     under (internal and root programs; a leaf program ignores it);
//   - the log heights of the program's own chips, which node children are
//     verified under with key (internal program);
//   - for each of the slots, an active flag (0 or 1), a leaf flag
//     (internal and root programs) and the cells of the child's proof as the
//     verifier assigns them.
//
// The given children fill the first slots, the other slots are inactive
// copies of the first child. It fails on a child whose proof the verifier
// does not accept.
func (p *Program) Inputs(key field.Octuplet, children ...Child) ([]recursion.Cell, error) {
	arity := numSlots(p.Kind)
	if len(children) < 1 || len(children) > arity {
		return nil, fmt.Errorf("node: %d children, want 1 to %d", len(children), arity)
	}
	// slots[c] is the slot of child c after its active flag: the leaf flag
	// (internal and root programs) and the proof cells.
	slots := make([][]recursion.Cell, len(children))
	for c, child := range children {
		sys := p.childSys
		if p.Kind != Leaf && !child.Leaf {
			sys = p.nodeSys
		}
		proof, err := p.verifier.Assign(sys, child.Proof, child.Pub)
		if err != nil {
			return nil, fmt.Errorf("node: child %d: %w", c, err)
		}
		if len(proof) != p.numProofCells {
			return nil, fmt.Errorf("node: child %d: the verifier assigns %d cells, want %d", c, len(proof), p.numProofCells)
		}
		if p.Kind != Leaf {
			var leaf field.Element
			if child.Leaf {
				leaf.SetOne()
			}
			slots[c] = append(slots[c], recursion.ScalarCell(leaf))
		}
		slots[c] = append(slots[c], proof...)
	}

	cells := make([]recursion.Cell, 0, 1+arity*(1+len(slots[0])))
	if p.Kind != Leaf {
		cells = append(cells, recursion.Cell(key))
	}
	if p.Kind == Internal {
		for _, lg := range verifier.LogHeights(p.Sys) {
			cells = append(cells, recursion.ScalarCell(field.NewElement(uint64(lg))))
		}
	}
	for c := range arity {
		var active field.Element
		slot := slots[0]
		if c < len(children) {
			active.SetOne()
			slot = slots[c]
		}
		cells = append(cells, recursion.ScalarCell(active))
		cells = append(cells, slot...)
	}
	return cells, nil
}

// ProveChildren executes the program on key and the children (see
// [Program.Inputs]), proves the execution and verifies the proof under the
// program key. Children that disagree on a propagated value, a key box
// breaking the key rule, or at the root an unbalanced bus or a seed that is
// not the digest of the contributions, fail at verification: the machine's
// equality assertions are checked by the proof, not by the execution.
func (p *Program) ProveChildren(key field.Octuplet, children ...Child) (wiop.Proof, wiop.PublicInput, error) {
	cells, err := p.Inputs(key, children...)
	if err != nil {
		return wiop.Proof{}, nil, err
	}
	run, err := p.Execute(cells)
	if err != nil {
		return wiop.Proof{}, nil, fmt.Errorf("node: %w", err)
	}
	proof, pub := p.Prove(run)
	if err := p.Verify(proof, pub); err != nil {
		return wiop.Proof{}, nil, fmt.Errorf("node: verifying the node proof: %w", err)
	}
	return proof, pub, nil
}

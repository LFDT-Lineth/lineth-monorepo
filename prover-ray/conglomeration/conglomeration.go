// Package conglomeration reduces the shard proofs of a sharded execution to a
// single root proof through a tree of merges of up to [RecursionLeafArity]
// shard proofs or [RecursionTreeArity] merged nodes each
// ([RecursionRootArity] for the root merge), performed by a
// [Merger]: [RecursionMerger] proves the merges
// with the recursion machine's node programs (package recursionguests/node),
// [MockMerger] produces no proof, for dev and test.
//
// Every node under the root exposes the public-input layout of a shard proof
// (see zkcdriver/risc5), which a merged node extends with the node programs'
// key box. Across shards, the message-bus products multiply and the shared
// randomness contributions add; the program VK, the guest output and the
// shared randomness seed γ are the same on every shard. At the root, every
// message-bus handle balances and γ is the seed the contributions add up to:
// that is the external check of γ the message-bus compiler leaves to the
// conglomeration (see the soundness precondition in package messagebus). The
// root proof of a [RecursionRoot] exposes the guest output and the program VK
// only; the mock's root keeps the shard layout.
//
// A merge takes children of one [Kind] only: shard proofs are verified by the
// leaf program and merged nodes by the internal program, which serves every
// level, so the tree has any shape. A lone shard proof is lifted into a
// merged node by a single-child merge, so the root checks only ever run on
// merged nodes. A node's Kind and Coverage are host-side labels. A wrong Kind
// fails the merge, which verifies a child under the key its Kind implies. No
// proof sees Coverage: the host checks it for duplicates and completeness,
// and the only in-proof binding of the shard set is γ, the digest of the
// contributions added over the shards under the root. That binding holds for
// a bounded number of shards only, which no proof enforces yet: a child may
// appear any number of times under a node (see issue #4491).
package conglomeration

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// Kind tells a shard proof from a node merged by the [Merger].
type Kind int

const (
	// Shard is a shard proof, whose Coverage is its single shard index. The
	// zero value, so a [Node] built from a shard proof needs no Kind.
	Shard Kind = iota
	// Merged is a node returned by [Merger.Merge], whose Coverage is the
	// sorted, duplicate-free union of its children's.
	Merged
)

// Node is a proof in the conglomeration tree: a shard proof or a merged node,
// told apart by Kind. Every merged node under the root exposes the same layout,
// so merged nodes can be the children of another node at any depth.
type Node struct {
	Kind     Kind
	Coverage []uint
	Proof    wiop.Proof
	Pub      wiop.PublicInput
}

// RecursionTreeArity is the maximum number of merged nodes under a node of
// the conglomeration tree, and RecursionLeafArity the maximum number of shard
// proofs: the most proofs one recursion step verifies, fewer for shard proofs,
// which cost more to verify (see node.LeafArity). RecursionRootArity is the
// maximum number of merged nodes under the root (see node.RootArity), at most
// RecursionTreeArity: a [Reducer] merges RecursionTreeArity ready nodes before
// it knows of the root merge.
const (
	RecursionTreeArity = node.Arity
	RecursionLeafArity = node.LeafArity
	RecursionRootArity = node.RootArity
)

// Merger performs the merge steps of the conglomeration tree. A [Reducer]
// calls Merge from several goroutines at a time, so Merge must be safe for
// concurrent use.
type Merger interface {
	// Merge verifies children of the same [Kind], 1 to [RecursionLeafArity]
	// shard proofs or up to [RecursionTreeArity] merged nodes, and returns
	// their parent, a [Merged] node covering the union of their
	// coverage. A single child is accepted for a shard proof only: the lift
	// that turns a lone shard proof into a merged node. It rejects a child
	// count out of that range, mixed kinds, overlapping coverage, a child of
	// another public-input shape, and children that disagree on the public
	// inputs every shard shares: the program VK, the guest output and, when
	// the system has one, the shared randomness seed γ.
	Merge(children []Node) (Node, error)
}

// Finalizer performs the root merge of the tree of a [Merger], for one target
// verifier of the root proof: one Merger can have several Finalizers.
type Finalizer interface {
	// Finalize is the root merge, the last merge of the tree: it verifies 1
	// to [RecursionRootArity] [Merged] nodes as Merge does and runs the root
	// checks on their parent, which covers all numShards shards: its coverage
	// is exactly {0..numShards-1}, every message-bus handle balances and,
	// when the system has one, γ is the seed the shards' contributions add up
	// to. It returns the root proof.
	Finalize(children []Node, numShards uint) (Node, error)
}

// checkChildren checks the child count and kinds of [Merger.Merge].
func checkChildren(children []Node) error {
	arity := RecursionTreeArity
	if len(children) > 0 && children[0].Kind == Shard {
		arity = RecursionLeafArity
	}
	if len(children) < 1 || len(children) > arity {
		return fmt.Errorf("merging %d nodes, want 1 to %d", len(children), arity)
	}
	first := children[0]
	if first.Kind != Shard && first.Kind != Merged {
		return fmt.Errorf("node %v has unknown kind %d", first.Coverage, first.Kind)
	}
	for _, child := range children[1:] {
		if child.Kind != first.Kind {
			return fmt.Errorf("merging nodes %v and %v of different kinds", first.Coverage, child.Coverage)
		}
	}
	if len(children) == 1 && first.Kind != Shard {
		return fmt.Errorf("merging the single merged node %v: only a shard proof is lifted alone", first.Coverage)
	}
	return nil
}

// checkRoot checks the child count and kinds of [Finalizer.Finalize].
func checkRoot(children []Node) error {
	if len(children) < 1 || len(children) > RecursionRootArity {
		return fmt.Errorf("finalizing %d nodes, want 1 to %d", len(children), RecursionRootArity)
	}
	for _, child := range children {
		if child.Kind != Merged {
			return fmt.Errorf("finalizing the shard proof %v, want a merged node", child.Coverage)
		}
	}
	return nil
}

// mergeCoverage merges two sorted, duplicate-free coverages, failing on a
// shard covered by both.
func mergeCoverage(a, b []uint) ([]uint, error) {
	merged := make([]uint, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			merged = append(merged, a[i])
			i++
		case b[j] < a[i]:
			merged = append(merged, b[j])
			j++
		default:
			return nil, fmt.Errorf("shard %d is covered twice", a[i])
		}
	}
	merged = append(merged, a[i:]...)
	merged = append(merged, b[j:]...)
	return merged, nil
}

// checkCoverageComplete checks that the sorted, duplicate-free coverage is
// exactly {0..numShards-1}, naming the first missing or unexpected shard.
func checkCoverageComplete(coverage []uint, numShards uint) error {
	for k := uint(0); k < numShards; k++ {
		if k >= uint(len(coverage)) || coverage[k] != k {
			return fmt.Errorf("missing shard %d", k)
		}
	}
	if uint(len(coverage)) > numShards {
		return fmt.Errorf("unexpected shard %d, the trace has %d shards", coverage[numShards], numShards)
	}
	return nil
}

// DefaultMaxInFlightMerges bounds the concurrent [Merger.Merge] calls of a
// [Reducer]: a real merged node is a full proof and competes for memory with
// shard proving.
const DefaultMaxInFlightMerges = 1

// Reducer reduces the nodes pushed to it by [Reducer.Add] to a single merged
// node. It merges [RecursionLeafArity] ready shard proofs, or
// [RecursionTreeArity] ready merged nodes, in arrival order, in the
// background as soon as they are available, at most
// maxInFlight merges at a time, and waits for more nodes or running merges
// rather than merge fewer. Only [Reducer.Close], once nothing more can
// arrive, merges the fewer nodes left: the shard proofs first (a lone one is
// lifted), then the merged nodes, so only the last merge of each kind has
// fewer children. The last merge is the root merge, [Finalizer.Finalize], when
// the node covers all the shards: the root is the last node of the tree, not
// a node over it.
type Reducer struct {
	merger      Merger
	maxInFlight int

	mu       sync.Mutex
	cond     sync.Cond // signalled when a merge completes
	shards   []Node    // ready shard proofs
	merged   []Node    // ready merged nodes
	inFlight int
	err      error                               // the first merge failure
	last     func(children []Node) (Node, error) // the last merge given to Close
}

// NewReducer returns a reducer merging with merger, at most maxInFlight
// merges at a time. maxInFlight must be at least 1; merger is called as soon
// as one node is added.
func NewReducer(merger Merger, maxInFlight int) *Reducer {
	r := &Reducer{merger: merger, maxInFlight: maxInFlight}
	r.cond.L = &r.mu
	return r
}

// Add pushes a shard proof or a merged node, starting a merge if enough
// nodes of its kind are ready. It returns the error of a merge that failed
// since the previous call, if any: the reduction is then lost and the caller
// need not prove the remaining shards. Add must not be called after
// [Reducer.Close].
func (r *Reducer) Add(node Node) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	switch node.Kind {
	case Shard:
		r.shards = append(r.shards, node)
	case Merged:
		r.merged = append(r.merged, node)
	default:
		return fmt.Errorf("node %v has unknown kind %d", node.Coverage, node.Kind)
	}
	r.startFullMerges()
	return nil
}

// Close waits for the running merges, performs the last merges of the tree
// and returns the resulting merged node, or the error of the first failed
// merge. last, if given, is the last merge, called once with the 1 to
// [RecursionRootArity] merged nodes left, nothing else running: the root
// merge of a reducer over every shard. More nodes than that are merged
// first. Without last, the nodes left are merged
// by the merger, and a single one is returned as is.
func (r *Reducer) Close(last func(children []Node) (Node, error)) (Node, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = last
	for {
		r.startFullMerges()
		for r.inFlight > 0 && r.err == nil {
			r.cond.Wait()
		}
		if r.err != nil {
			return Node{}, r.err
		}
		// At most the children of one merge of a kind are left and nothing
		// more will arrive: the last merge of that kind, the shard proofs
		// first since their result is a merged node.
		switch {
		case len(r.shards) > 0:
			r.start(&r.shards, len(r.shards))
		case len(r.merged) == 0:
			return Node{}, errors.New("no node was added")
		case r.last != nil && len(r.merged) <= RecursionRootArity:
			children := r.merged
			r.merged = nil
			return r.last(children)
		case len(r.merged) > 1:
			r.start(&r.merged, len(r.merged))
		default:
			return r.merged[0], nil
		}
	}
}

// startFullMerges starts merges of RecursionLeafArity ready shard proofs and
// of RecursionTreeArity ready merged nodes as long as there are enough and
// the in-flight bound allows, the shard proofs first to free the larger
// proofs sooner. Once Close has a last merge, up to
// max(RecursionTreeArity-1, RecursionRootArity) merged nodes are left to
// Close, which merges them into one node if they are more than
// RecursionRootArity. Called with mu held.
func (r *Reducer) startFullMerges() {
	for r.inFlight < r.maxInFlight && len(r.shards) >= RecursionLeafArity {
		r.start(&r.shards, RecursionLeafArity)
	}
	full := RecursionTreeArity
	if r.last != nil {
		full = max(full, RecursionRootArity+1)
	}
	for r.inFlight < r.maxInFlight && len(r.merged) >= full {
		r.start(&r.merged, RecursionTreeArity)
	}
}

// start merges the first k ready nodes of a kind in the background; the
// result is a ready merged node. Called with mu held.
func (r *Reducer) start(ready *[]Node, k int) {
	children := slices.Clone((*ready)[:k])
	*ready = slices.Delete(*ready, 0, k)
	r.inFlight++
	go func() {
		node, err := r.merger.Merge(children)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.inFlight--
		switch {
		case err != nil:
			if r.err == nil {
				r.err = err
			}
		default:
			r.merged = append(r.merged, node)
			r.startFullMerges()
		}
		r.cond.Broadcast()
	}()
}

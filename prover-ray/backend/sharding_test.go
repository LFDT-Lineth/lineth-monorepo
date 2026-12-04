package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/wioptest"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/stretchr/testify/require"
)

// shardedTestCore builds a Core with the all-in-one minimal ELF as its only
// guest and the given shard size, merging through the recursion merger, and
// returns the guest's Program ID. The shard proofs are real, at a low FRI
// query count, and the merges verify them with the in-machine verifier. The
// guest runs ~300 instructions, so a shard size of 100 yields 3 shards.
func shardedTestCore(t *testing.T, shardSize uint64) (*Core, [32]byte) {
	t.Helper()
	binF, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	binBytes, err := binF.MarshalBinary()
	require.NoError(t, err)
	binPath := filepath.Join(t.TempDir(), "circuit.bin")
	require.NoError(t, os.WriteFile(binPath, binBytes, 0o600))

	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)

	// the shard proofs at 2 queries: the leaf program verifies every query
	c, err := newFull(Config{CircuitBinPath: binPath, GuestsDir: dir, ShardSize: shardSize}, ProverModeFull,
		pcs.WithFRINumQueries(2))
	require.NoError(t, err)
	merger, err := conglomeration.NewRecursionMerger(c.sys, verifier.New, wioptest.TestingCompileOptions()...)
	require.NoError(t, err)
	c.merger = merger
	c.root, err = merger.NewRoot(wioptest.TestingCompileOptions()...)
	require.NoError(t, err)
	return c, id
}

// runProveShards runs runProve on c for the given shards of the empty job of
// guest id.
func runProveShards(t *testing.T, ctx context.Context, c *Core, id [32]byte, indexes ...uint) (conglomeration.Node, uint, error) {
	t.Helper()
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.buildInputs(Job{ShardIndexes: indexes}, g)
	require.NoError(t, err)
	return c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, indexes)
}

// TestRunProve_ShardIndexes checks that runProve lazily traces and proves the
// requested shards of a sharded trace, returning the root when they are all
// requested and a node otherwise, and rejects shard indexes the trace does
// not have.
func TestRunProve_ShardIndexes(t *testing.T) {
	c, id := shardedTestCore(t, 100)
	ctx := context.Background()

	t.Run("all shards", func(t *testing.T) {
		node, numShards, err := runProveShards(t, ctx, c, id)
		require.NoError(t, err)
		require.Equal(t, uint(3), numShards, "the trace should have 3 shards")
		require.Equal(t, []uint{0, 1, 2}, node.Coverage, "the root should cover every shard")
		require.Equal(t, conglomeration.Merged, node.Kind, "the root should be a merged node")
		requireRoot(t, c, node)
	})

	t.Run("strict subset", func(t *testing.T) {
		node, numShards, err := runProveShards(t, ctx, c, id, 1)
		require.NoError(t, err)
		require.Equal(t, uint(3), numShards)
		require.Equal(t, []uint{1}, node.Coverage, "the node should cover the requested shard only")
		require.Equal(t, conglomeration.Shard, node.Kind, "a single requested shard is returned as a shard proof")
		require.NoError(t, c.sys.Verify(node.Proof, node.Pub), "an unmerged shard proof should verify")
	})

	t.Run("out of range", func(t *testing.T) {
		_, _, err := runProveShards(t, ctx, c, id, 3)
		require.ErrorContains(t, err, "shard index 3 out of range, the trace has 3 shards")
	})
}

// TestRunProve_SeveralLeafNodes proves a trace of more than
// RecursionLeafArity shards over the real shard layout, so that the reducer
// merges in the background and the root is over several leaf nodes. The
// internal program needs more than RecursionTreeArity leaf nodes (see
// conglomeration.TestRecursionMerger_Reduce).
func TestRunProve_SeveralLeafNodes(t *testing.T) {
	c, id := shardedTestCore(t, 40)
	node, numShards, err := runProveShards(t, context.Background(), c, id)
	require.NoError(t, err)
	require.Greater(t, numShards, uint(conglomeration.RecursionLeafArity), "the trace should need more than one leaf merge")
	coverage := make([]uint, numShards)
	for i := range coverage {
		coverage[i] = uint(i)
	}
	require.Equal(t, coverage, node.Coverage, "the root should cover every shard")
	requireRoot(t, c, node)
}

// requireRoot checks that node is a root proof of c's recursion root: its proof
// verifies and every bus handle balances.
func requireRoot(t *testing.T, c *Core, node conglomeration.Node) {
	t.Helper()
	require.NoError(t, c.root.(*conglomeration.RecursionRoot).Verify(node), "the root proof should verify")
	for h, p := range messagebus.GetProducts(c.sys, node.Pub) {
		diff := p.Sub(field.ElemOne())
		require.True(t, diff.IsZero(), "bus handle %d should balance at the root", h)
	}
}

// TestRunProve_Sharded_NoMerger_NotImplemented checks that a sharded trace
// is not proved without a merger: the in-shard bus check is off, so the
// shard proofs cannot be checked without the root.
func TestRunProve_Sharded_NoMerger_NotImplemented(t *testing.T) {
	c, id := shardedTestCore(t, 100)
	c.merger = nil
	_, _, err := runProveShards(t, context.Background(), c, id)
	require.ErrorIs(t, err, ErrNotImplemented)
}

// TestRunProve_Unsharded_ReturnsShardProof checks that without sharding the
// single shard's proof is returned as is, with no merger involved.
func TestRunProve_Unsharded_ReturnsShardProof(t *testing.T) {
	c, id := shardedTestCore(t, 0)
	c.merger = nil
	node, numShards, err := runProveShards(t, context.Background(), c, id)
	require.NoError(t, err)
	require.Equal(t, uint(1), numShards, "an unsharded trace is a single shard")
	require.Equal(t, []uint{0}, node.Coverage)
	require.NoError(t, c.sys.Verify(node.Proof, node.Pub), "the shard proof should verify")
}

// TestRunProve_Cancelled checks that a cancelled context stops runProve before
// any shard is proved.
func TestRunProve_Cancelled(t *testing.T) {
	c, id := shardedTestCore(t, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := runProveShards(t, ctx, c, id)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "before shard 0")
}

// TestRunProve_TraceFailureIsAnError checks that a tracing failure fails the
// job instead of panicking the process.
func TestRunProve_TraceFailureIsAnError(t *testing.T) {
	c, _ := shardedTestCore(t, 100)
	_, _, err := c.runProve(context.Background(), &zkcdriver.PreReadInputs{Inputs: map[string]bit.Array{}}, nil)
	require.ErrorContains(t, err, "tracing:")
}

// TestSanityCheckJobs_ShardIndexes checks the validation of [Job.ShardIndexes].
func TestSanityCheckJobs_ShardIndexes(t *testing.T) {
	cases := []struct {
		name      string
		indexes   []uint
		shardSize uint64
		wantErr   string
	}{
		{name: "empty", indexes: nil, shardSize: 0},
		{name: "unsorted", indexes: []uint{2, 0, 1}, shardSize: 10},
		{name: "non-zero without sharding", indexes: []uint{1}, shardSize: 0, wantErr: "non-zero shard size"},
		{name: "duplicate", indexes: []uint{3, 1, 3}, shardSize: 10, wantErr: "duplicate shard index 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sanityCheckJobs(Job{ShardIndexes: tc.indexes}, tc.shardSize)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestProveFull_Subset_ReturnsNode checks that a job over a strict subset of
// the shards yields a conglomeration node, never a final proof.
func TestProveFull_Subset_ReturnsNode(t *testing.T) {
	c, id := shardedTestCore(t, 100)
	res := c.Prove(context.Background(), Job{ID: "job", GuestProgramID: id, ShardIndexes: []uint{1}})
	require.NoError(t, res.Err)
	require.Equal(t, ResultStatusNode, res.Status, "a subset of the shards is a node, not a final proof")
	require.Nil(t, res.ProofBytes, "a node carries no serialized proof")
	require.NotNil(t, res.Node)
	require.Equal(t, []uint{1}, res.Node.Coverage)
	require.Equal(t, uint(3), res.NumShards)
}

// TestShardSizeHint checks what the error says to change when a shard does not
// fit in a column.
func TestShardSizeHint(t *testing.T) {
	cases := map[string]struct {
		shardSize uint64
		noMerger  bool
		shard     uint
		want      string
	}{
		"unsharded":     {0, false, 0, "set shard_size to split the trace into shards"},
		"no merger":     {0, true, 0, "this mode cannot split the trace into shards yet"},
		"first shard":   {100, false, 0, "it does not help for ram in shard 0 or for blobs_data"},
		"a later shard": {100, false, 1, "it does not help for blobs_data"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &Core{cfg: Config{ShardSize: tc.shardSize}}
			if !tc.noMerger {
				c.merger = conglomeration.NewMockMerger(nil)
			}
			require.Contains(t, c.shardSizeHint(tc.shard), tc.want, "the hint should say what to change")
		})
	}
}

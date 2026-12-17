package backend

import (
	"context"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/stretchr/testify/require"
)

// shardedTestCore builds a Core with the all-in-one minimal ELF as its only
// guest and the given profile, merging through the recursion merger, and
// returns the guest's Program ID. The shard proofs are real, at a low FRI
// query count, and the merges verify them with the in-machine verifier. The
// guest runs ~300 instructions, so profile.Test() (FirstShardSize=1,
// ShardSize=100) yields 4 shards.
func shardedTestCore(t *testing.T, prof profile.SystemProfile) (*Core, [32]byte) {
	t.Helper()
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)

	c, err := New(Config{GuestsDir: dir, Profile: prof})
	require.NoError(t, err)
	merger, err := conglomeration.NewRecursionMerger(c.sys, prof.Arities, verifier.New, compilers.ConfigurePCS(prof.Node...))
	require.NoError(t, err)
	c.merger = merger
	c.root, err = merger.NewRoot(compilers.ConfigurePCS(prof.Roots[targets.Zig]...))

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
	c, id := shardedTestCore(t, profile.Test())
	ctx := context.Background()

	t.Run("all shards", func(t *testing.T) {
		node, numShards, err := runProveShards(t, ctx, c, id)
		require.NoError(t, err)
		require.Equal(t, uint(4), numShards, "the trace should have 4 shards")
		require.Equal(t, []uint{0, 1, 2, 3}, node.Coverage, "the root should cover every shard")
		require.Equal(t, conglomeration.Merged, node.Kind, "the root should be a merged node")
		requireRoot(t, c, node)
	})

	t.Run("strict subset", func(t *testing.T) {
		node, numShards, err := runProveShards(t, ctx, c, id, 1)
		require.NoError(t, err)
		require.Equal(t, uint(4), numShards)
		require.Equal(t, []uint{1}, node.Coverage, "the node should cover the requested shard only")
		require.Equal(t, conglomeration.Shard, node.Kind, "a single requested shard is returned as a shard proof")
		require.NoError(t, c.sys.Verify(node.Proof, node.Pub), "an unmerged shard proof should verify")
	})

	t.Run("out of range", func(t *testing.T) {
		_, _, err := runProveShards(t, ctx, c, id, 4)
		require.ErrorContains(t, err, "shard index 4 out of range, the trace has 4 shards")
	})
}

// TestRunProve_SeveralLeafNodes proves a trace of more than
// Arities.Leaf shards over the real shard layout, so that the reducer
// merges in the background and the root is over an internal node merging
// several leaf nodes.
func TestRunProve_SeveralLeafNodes(t *testing.T) {
	c, id := shardedTestCore(t, profile.Test().WithShardSize(40))
	node, numShards, err := runProveShards(t, context.Background(), c, id)
	require.NoError(t, err)
	require.Greater(t, numShards, uint(c.profile.Arities.Leaf), "the trace should need more than one leaf merge")
	coverage := make([]uint, numShards)
	for i := range coverage {
		coverage[i] = uint(i)
	}
	require.Equal(t, coverage, node.Coverage, "the root should cover every shard")
	requireRoot(t, c, node)
}

// requireRoot checks that node is a root proof of c's recursion root: its proof
// verifies and it exposes the statement only, the program VK where the shard
// system has it, which is where the backend reads it (see Core.programVK).
func requireRoot(t *testing.T, c *Core, node conglomeration.Node) {
	t.Helper()
	root := c.root.(*conglomeration.RecursionRoot)
	require.NoError(t, root.Verify(node), "the root proof should verify")
	require.Len(t, node.Pub, risc5.NumGuestPublicOutputs+risc5.NumProgramVK, "the root should expose the statement only")
	require.Equal(t, risc5.GetProgramVK(root.System(), node.Pub), risc5.GetProgramVK(c.sys, node.Pub),
		"the root should expose the program VK where the shard system has it")
}

// TestRunProve_Sharded_NoMerger_NotImplemented checks that a sharded trace
// is not proved without a merger: the in-shard bus check is off, so the
// shard proofs cannot be checked without the root.
func TestRunProve_Sharded_NoMerger_NotImplemented(t *testing.T) {
	c, id := shardedTestCore(t, profile.Test())
	c.merger = nil
	_, _, err := runProveShards(t, context.Background(), c, id)
	require.ErrorIs(t, err, ErrNotImplemented)
}

// TestRunProve_Unsharded_ReturnsShardProof checks that without sharding the
// single shard's proof is returned as is, with no merger involved.
func TestRunProve_Unsharded_ReturnsShardProof(t *testing.T) {
	c, id := shardedTestCore(t, profile.Test().WithoutSharding())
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
	c, id := shardedTestCore(t, profile.Test())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := runProveShards(t, ctx, c, id)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "before shard 0")
}

// TestRunProve_TraceFailureIsAnError checks that a tracing failure fails the
// job instead of panicking the process.
func TestRunProve_TraceFailureIsAnError(t *testing.T) {
	c, _ := shardedTestCore(t, profile.Test())
	_, _, err := c.runProve(context.Background(), &zkcdriver.PreReadInputs{Inputs: map[string]bit.Array{}}, nil)
	require.ErrorContains(t, err, "tracing:")
}

// TestSanityCheckJobs_ShardIndexes checks the validation of [Job.ShardIndexes].
func TestSanityCheckJobs_ShardIndexes(t *testing.T) {
	cases := []struct {
		name    string
		indexes []uint
		sharded bool
		wantErr string
	}{
		{name: "empty", indexes: nil, sharded: false},
		{name: "unsorted", indexes: []uint{2, 0, 1}, sharded: true},
		{name: "non-zero without sharding", indexes: []uint{1}, sharded: false, wantErr: "requires sharding"},
		{name: "duplicate", indexes: []uint{3, 1, 3}, sharded: true, wantErr: "duplicate shard index 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sanityCheckJobs(Job{ShardIndexes: tc.indexes}, tc.sharded)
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
	c, id := shardedTestCore(t, profile.Test())
	res := c.Prove(context.Background(), Job{ID: "job", GuestProgramID: id, ShardIndexes: []uint{1}})
	require.NoError(t, res.Err)
	require.Equal(t, ResultStatusNode, res.Status, "a subset of the shards is a node, not a final proof")
	require.Nil(t, res.ProofBytes, "a node carries no serialized proof")
	require.NotNil(t, res.Node)
	require.Equal(t, []uint{1}, res.Node.Coverage)
	require.Equal(t, uint(4), res.NumShards)
}

// TestShardSizeHint checks what the error says to change when a shard does not
// fit in a column.
func TestShardSizeHint(t *testing.T) {
	cases := map[string]struct {
		prof     profile.SystemProfile
		noMerger bool
		shard    uint
		want     string
	}{
		"unsharded":     {profile.Test().WithoutSharding(), false, 0, "the profile has sharding disabled"},
		"no merger":     {profile.Test().WithoutSharding(), true, 0, "this mode cannot split the trace into shards yet"},
		"first shard":   {profile.Test(), false, 0, "it does not help for ram in shard 0 or for blobs_data"},
		"a later shard": {profile.Test(), false, 1, "it does not help for blobs_data"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &Core{profile: tc.prof}
			if !tc.noMerger {
				var err error
				c.merger, err = conglomeration.NewMockMerger(nil, tc.prof.Arities)
				require.NoError(t, err)
			}
			require.Contains(t, c.shardSizeHint(tc.shard), tc.want, "the hint should say what to change")
		})
	}
}

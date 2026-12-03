package backend

import (
	"context"
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/proofserialization"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/stretchr/testify/require"
)

// testProfile is the profile of full at two FRI queries.
func testProfile() profile {
	queries := pcs.WithFRINumQueries(2)
	return profile{
		shard: []compilers.Option{compilers.ConfigurePCS(pcs.WithSizeOblivious(), queries)},
		node:  []compilers.Option{compilers.ConfigurePCS(queries)},
		roots: map[VerifierTarget][]compilers.Option{
			TargetZig:   {compilers.ConfigurePCS(pcs.WithColumnElision(), pcs.WithOptimalMerkleCap(), queries)},
			TargetGnark: {compilers.ConfigurePCS(pcs.WithMerkleHash(fri.MerkleHashBNPacked), queries)},
		},
	}
}

// shardedTestCore builds a full Core, at the test profile, with the all-in-one
// minimal ELF as its only guest and the given shard size, merging through the
// recursion merger on the in-machine verifier, and returns the guest's Program
// ID. The guest runs ~300 instructions, so a shard size of 100 yields 3 shards.
func shardedTestCore(t *testing.T, shardSize uint64) (*Core, [32]byte) {
	t.Helper()
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)

	c, err := newFull(Config{GuestsDir: dir, ShardSize: shardSize, Targets: []VerifierTarget{TargetZig}},
		ProverModeFull, testProfile())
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
	return c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, indexes, ProofTypeL2Execution)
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
// verifies and it exposes the statement only.
func requireRoot(t *testing.T, c *Core, node conglomeration.Node) {
	t.Helper()
	require.NoError(t, c.roots[TargetZig].(*conglomeration.RecursionRoot).Verify(node), "the root proof should verify")
	require.Len(t, node.Pub, risc5.NumGuestPublicOutputs+risc5.NumProgramVK, "the root should expose the statement only")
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
	_, _, err := c.runProve(context.Background(), &zkcdriver.PreReadInputs{Inputs: map[string]bit.Array{}}, nil, ProofTypeL2Execution)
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
	c, _ := shardedTestCore(t, 100)
	// full runs the guest first, so the guest must write a valid output.
	hash, framed := referenceFrame(t)
	id := writeGuest(t, c.guests.Dir, minimal_elf.OutputAndLogELF(hash, framed))
	res := c.Prove(context.Background(), Job{
		ID: "job", Type: ProofTypeL2Execution, GuestProgramID: id, ShardIndexes: []uint{1},
	})
	require.NoError(t, res.Err)
	require.Equal(t, ResultStatusNode, res.Status, "a subset of the shards is a node, not a final proof")
	require.Nil(t, res.ProofBytes, "a node carries no serialized proof")
	require.NotNil(t, res.Node)
	require.Equal(t, []uint{1}, res.Node.Coverage)
	require.Greater(t, res.NumShards, uint(1), "the trace should have several shards")
}

// TestProveFull proves a job in full on the in-machine verifier: the result
// carries the guest's public inputs and output, and the image of the root
// proof, whose statement is the guest output hash and the program VK.
func TestProveFull(t *testing.T) {
	c, _ := shardedTestCore(t, devPartialShardSize)
	hash, framed := referenceFrame(t)
	id := writeGuest(t, c.guests.Dir, minimal_elf.OutputAndLogELF(hash, framed))

	res := c.Prove(context.Background(), Job{ID: "job", Type: ProofTypeL2Execution, GuestProgramID: id})
	require.Equal(t, ResultStatusOK, res.Status, "prove err: %v", res.Err)
	require.Equal(t, referencePublicInputs(t), res.PublicInputs, "the public inputs should be decoded from the guest output")
	require.Equal(t, slices.Concat(hash, framed), res.GuestOutput, "the guest output should be returned")
	require.NotEqual(t, [32]byte{}, res.ProgramVK, "the program VK should be the commitment to the program")

	input, err := proofserialization.Decode(res.ProofBytes, proofserialization.GuestBase)
	require.NoError(t, err, "the proof should be an image for the guest base")
	want := make([]proofserialization.Scalar, 0, len(hash)+risc5.NumProgramVK)
	for _, b := range hash {
		want = append(want, proofserialization.ScalarFrom(field.ElemFromBase(field.NewElement(uint64(b)))))
	}
	for i := range risc5.NumProgramVK {
		var limb field.Element
		limb.SetBytes(res.ProgramVK[4*i : 4*i+4])
		want = append(want, proofserialization.ScalarFrom(field.ElemFromBase(limb)))
	}
	require.Equal(t, want, input.PublicInputs, "the statement should be the output hash, then the program VK")
}

// TestRootSystem_ZigVerifier checks that the Zig verifier of the root of the
// zig target can be generated: the guests of the next layer are built with it.
func TestRootSystem_ZigVerifier(t *testing.T) {
	c, _ := shardedTestCore(t, 100)
	sys, err := c.RootSystem(TargetZig)
	require.NoError(t, err)
	src, err := zig.EmitSystem(sys, "test")
	require.NoError(t, err, "verifier-ray should support every verifier action of the root system")
	require.Contains(t, string(src), "system_0_spec", "the source should declare the root system")
}

// TestProveDevFullDummyWrap proves an aggregation job on the real tree, with
// the root of the gnark target: the proof is a gnark devmode proof of the
// root's statement. full needs the keys of the gnark wrapper instead.
func TestProveDevFullDummyWrap(t *testing.T) {
	hash, framed := aggregationFrame(t, referenceAggregationOutput)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	cfg := Config{GuestsDir: dir, ShardSize: devPartialShardSize, Targets: []VerifierTarget{TargetGnark}}
	job := Job{ID: "job", Type: ProofTypeRollupAggregation, GuestProgramID: id}

	c, err := newFull(cfg, ProverModeDevFullDummyWrap, testProfile())
	require.NoError(t, err)
	res := c.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, res.Status, "prove err: %v", res.Err)
	require.Equal(t, referenceAggregationPublicInputs(t), res.AggregationPublicInputs,
		"the aggregation public inputs should be decoded from the guest output")
	require.Len(t, res.ProofBytes, solidityPLONKProofSize, "the proof should be a gnark PLONK proof for L1")

	c.wrapper = nil // as in full without assets
	res = c.Prove(context.Background(), job)
	require.ErrorContains(t, res.Err, "set assets_dir", "full should not return a dummy proof")
}

// TestShardSizeHint checks what the error says to change when a shard does not
// fit in a column.
func TestShardSizeHint(t *testing.T) {
	cases := map[string]struct {
		shardSize uint64
		shard     uint
		want      string
	}{
		"unsharded":     {0, 0, "set shard_size to split the trace into shards"},
		"first shard":   {100, 0, "it does not help for ram in shard 0 or for blobs_data"},
		"a later shard": {100, 1, "it does not help for blobs_data"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &Core{cfg: Config{ShardSize: tc.shardSize}}
			require.Contains(t, c.shardSizeHint(tc.shard), tc.want, "the hint should say what to change")
		})
	}
}

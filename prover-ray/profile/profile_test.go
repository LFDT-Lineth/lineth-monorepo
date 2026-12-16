package profile

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForMode(t *testing.T) {
	full, err := ForMode("full")
	require.NoError(t, err)
	assert.Equal(t, NameFull, full.Name)
	assert.Equal(t, uint64(1), full.FirstShardSize)
	assert.Equal(t, uint64(1_000_000), full.ShardSize)
	assert.Equal(t, Arities{Leaf: 3, Internal: 6, Root: 1}, full.Arities)
	require.NoError(t, full.Validate())

	devPartial, err := ForMode("dev-partial")
	require.NoError(t, err)
	assert.Equal(t, NameDevPartial, devPartial.Name)
	assert.Equal(t, full.FirstShardSize, devPartial.FirstShardSize, "dev-partial splits shards at the same points as full")
	assert.Equal(t, full.ShardSize, devPartial.ShardSize)
	assert.Equal(t, full.Arities, devPartial.Arities, "dev-partial merges at the same arities as full")
	assert.Nil(t, devPartial.Shard)
	assert.Nil(t, devPartial.Node)
	require.NoError(t, devPartial.Validate())

	for _, rejected := range []string{"", "test", "dev-mock", "dev-zkvm", "dev-statement", "unknown"} {
		t.Run("rejects_"+rejected, func(t *testing.T) {
			_, err := ForMode(rejected)
			require.Error(t, err)
		})
	}
}

func TestBuiltinProfiles_ValidAndResolved(t *testing.T) {
	full := Full()
	require.NoError(t, full.Validate())
	shard, err := pcs.Resolve(full.Shard...)
	require.NoError(t, err)
	assert.Equal(t, 2, shard.RSBlowup)
	assert.Equal(t, 229, shard.FRINumQueries)
	assert.True(t, shard.ModuleGroups)
	assert.True(t, shard.FixedFRIDomain)

	node, err := pcs.Resolve(full.Node...)
	require.NoError(t, err)
	assert.Equal(t, shard, node)

	zig, err := pcs.Resolve(full.Roots[targets.Zig]...)
	require.NoError(t, err)
	assert.Equal(t, 2, zig.RSBlowup)
	assert.Equal(t, 229, zig.FRINumQueries)
	assert.Equal(t, fri.MerkleHashKoalaBear, zig.MerkleHash)
	assert.True(t, zig.ColumnElision)
	assert.Equal(t, "optimal", zig.MerkleCap)

	gnark, err := pcs.Resolve(full.Roots[targets.Gnark]...)
	require.NoError(t, err)
	assert.Equal(t, 2, gnark.RSBlowup)
	assert.Equal(t, 229, gnark.FRINumQueries)
	assert.Equal(t, fri.MerkleHashBNPacked, gnark.MerkleHash)
	assert.False(t, gnark.ColumnElision)
	assert.Equal(t, "none", gnark.MerkleCap)

	devPartial := DevPartial()
	require.NoError(t, devPartial.Validate())
	devZig, err := pcs.Resolve(devPartial.Roots[targets.Zig]...)
	require.NoError(t, err)
	assert.Equal(t, 1, devZig.FRINumQueries)
	assert.True(t, devZig.ColumnElision)
	assert.Equal(t, "optimal", devZig.MerkleCap)

	testProf := Test()
	require.NoError(t, testProf.Validate())
	assert.Equal(t, NameTest, testProf.Name)
	assert.Equal(t, full.Arities, testProf.Arities)
	testShard, err := pcs.Resolve(testProf.Shard...)
	require.NoError(t, err)
	assert.Equal(t, 2, testShard.FRINumQueries)
	assert.True(t, testShard.ModuleGroups)
	assert.True(t, testShard.FixedFRIDomain)
}

func TestShardingStrategy(t *testing.T) {
	full := Full()
	assert.True(t, full.Sharded())
	sharding := full.ShardingStrategy()
	require.NotNil(t, sharding)
	assert.Equal(t, zkcdriver.ShardFunction, sharding.Pivot())
	// First tick triggers checkpoint (FirstShardSize == 1), next tick does not (ShardSize == 1_000_000).
	clock := sharding.Clock()
	assert.True(t, clock(), "shard 0 should hold 1 R5 cycle")
	assert.False(t, clock(), "shard 1 should not end after 1 cycle")

	unsharded := Test().WithoutSharding()
	assert.False(t, unsharded.Sharded())
	assert.Nil(t, unsharded.ShardingStrategy())
	require.NoError(t, unsharded.Validate())

	zeroViaWith := Test().WithShardSize(0)
	assert.False(t, zeroViaWith.Sharded())
	assert.Nil(t, zeroViaWith.ShardingStrategy())

	// Restoring a non-zero shard size from unsharded sets FirstShardSize to 1.
	restored := unsharded.WithShardSize(500)
	assert.Equal(t, uint64(1), restored.FirstShardSize)
	assert.Equal(t, uint64(500), restored.ShardSize)
	require.NoError(t, restored.Validate())
}

func TestValidate_Errors(t *testing.T) {
	cases := map[string]struct {
		p       SystemProfile
		wantErr string
	}{
		"first zero rest non-zero": {
			Test().WithShardSizes(0, 100),
			"must both be zero or both non-zero",
		},
		"first non-zero rest zero": {
			Test().WithShardSizes(1, 0),
			"must both be zero or both non-zero",
		},
		"zero leaf arity": {
			Test().WithArities(Arities{Leaf: 0, Internal: 6, Root: 1}),
			"leaf arity 0 must be at least 1",
		},
		"internal arity below 2": {
			Test().WithArities(Arities{Leaf: 3, Internal: 1, Root: 1}),
			"internal arity 1 must be at least 2",
		},
		"zero root arity": {
			Test().WithArities(Arities{Leaf: 3, Internal: 6, Root: 0}),
			"root arity 0 must be between 1 and internal arity 6",
		},
		"root arity exceeds internal": {
			Test().WithArities(Arities{Leaf: 3, Internal: 6, Root: 7}),
			"root arity 7 must be between 1 and internal arity 6",
		},
		"conflicting shard PCS": {
			func() SystemProfile {
				p := Test()
				p.Shard = append(p.Shard, pcs.WithColumnElision())
				return p
			}(),
			"shard PCS",
		},
		"conflicting node PCS": {
			func() SystemProfile {
				p := Test()
				p.Node = append(p.Node, pcs.WithOptimalMerkleCap())
				return p
			}(),
			"node PCS",
		},
		"unknown target": {
			func() SystemProfile {
				p := Test()
				p.Roots[targets.Target("bogus")] = []pcs.Option{pcs.WithFRINumQueries(2)}
				return p
			}(),
			"unknown verifier target",
		},
		"conflicting root PCS": {
			func() SystemProfile {
				p := Test()
				p.Roots[targets.Zig] = []pcs.Option{pcs.WithSizeOblivious(), pcs.WithColumnElision()}
				return p
			}(),
			`root "zig" PCS`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, tc.p.Validate(), tc.wantErr)
			_, err := json.Marshal(tc.p)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestMarshalJSON_ChangesWhenAnyOptionChanges verifies that the canonical JSON
// encoding is deterministic and sensitive to any shard size or PCS option
// change across shard, node, and root stages.
func TestMarshalJSON_ChangesWhenAnyOptionChanges(t *testing.T) {
	base := Full()
	baseJSON, err := json.Marshal(base)
	require.NoError(t, err)

	// Deterministic byte-for-byte across repeated calls.
	again, err := json.Marshal(Full())
	require.NoError(t, err)
	assert.True(t, bytes.Equal(baseJSON, again), "JSON encoding must be byte-for-byte deterministic")

	// Built-in profiles differ from one another.
	for _, other := range []SystemProfile{DevPartial(), Test()} {
		otherJSON, err := json.Marshal(other)
		require.NoError(t, err)
		assert.NotEqual(t, baseJSON, otherJSON, "profile %q must print differently from full", other.Name)
	}

	// DevPartial omits shard and node (no PCS).
	devJSON, err := json.Marshal(DevPartial())
	require.NoError(t, err)
	var devMap map[string]any
	require.NoError(t, json.Unmarshal(devJSON, &devMap))
	assert.NotContains(t, devMap, "shard")
	assert.NotContains(t, devMap, "node")
	assert.Contains(t, devMap, "roots")

	// Mutating any individual field or PCS option changes the JSON output.
	mutations := map[string]func(SystemProfile) SystemProfile{
		"firstShardSize": func(p SystemProfile) SystemProfile {
			return p.WithShardSizes(2, p.ShardSize)
		},
		"shardSize": func(p SystemProfile) SystemProfile {
			return p.WithShardSize(500_000)
		},
		"arity_leaf": func(p SystemProfile) SystemProfile {
			return p.WithArities(Arities{Leaf: 4, Internal: 6, Root: 1})
		},
		"arity_internal": func(p SystemProfile) SystemProfile {
			return p.WithArities(Arities{Leaf: 3, Internal: 4, Root: 1})
		},
		"arity_root": func(p SystemProfile) SystemProfile {
			return p.WithArities(Arities{Leaf: 3, Internal: 6, Root: 2})
		},
		"shard_friQueries": func(p SystemProfile) SystemProfile {
			p.Shard = []pcs.Option{pcs.WithRSBlowup(2), pcs.WithFRINumQueries(100), pcs.WithSizeOblivious()}
			return p
		},
		"shard_rsBlowup": func(p SystemProfile) SystemProfile {
			p.Shard = []pcs.Option{pcs.WithRSBlowup(4), pcs.WithFRINumQueries(229), pcs.WithSizeOblivious()}
			return p
		},
		"node_friQueries": func(p SystemProfile) SystemProfile {
			p.Node = []pcs.Option{pcs.WithRSBlowup(2), pcs.WithFRINumQueries(100), pcs.WithSizeOblivious()}
			return p
		},
		"root_zig_noElision": func(p SystemProfile) SystemProfile {
			p.Roots[targets.Zig] = []pcs.Option{
				pcs.WithRSBlowup(2), pcs.WithFRINumQueries(229),
				pcs.WithMerkleHash(fri.MerkleHashKoalaBear), pcs.WithOptimalMerkleCap(),
			}
			return p
		},
		"root_zig_capHeight": func(p SystemProfile) SystemProfile {
			p.Roots[targets.Zig] = []pcs.Option{
				pcs.WithRSBlowup(2), pcs.WithFRINumQueries(229),
				pcs.WithMerkleHash(fri.MerkleHashKoalaBear), pcs.WithColumnElision(), pcs.WithMerkleCapHeight(4),
			}
			return p
		},
		"root_gnark_hash": func(p SystemProfile) SystemProfile {
			p.Roots[targets.Gnark] = []pcs.Option{
				pcs.WithRSBlowup(2), pcs.WithFRINumQueries(229), pcs.WithMerkleHash(fri.MerkleHashKoalaBear),
			}
			return p
		},
		"root_gnark_friQueries": func(p SystemProfile) SystemProfile {
			p.Roots[targets.Gnark] = []pcs.Option{
				pcs.WithRSBlowup(2), pcs.WithFRINumQueries(128), pcs.WithMerkleHash(fri.MerkleHashBNPacked),
			}
			return p
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			modified := mutate(Full())
			require.NoError(t, modified.Validate())
			gotJSON, err := json.Marshal(modified)
			require.NoError(t, err)
			assert.NotEqual(t, baseJSON, gotJSON)
		})
	}
}

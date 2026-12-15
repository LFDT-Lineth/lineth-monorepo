// Package profile holds the compiled-in proving system profiles: the
// circuit-shaping parameters (shard sizes, recursion arities, and PCS options)
// pinned by a prover-ray release.
//
// Production and dev modes with circuits ("full" and "dev-partial") obtain
// their profile via [ForMode], [Full], or [DevPartial]. [Test] is reachable
// from Go code only, never from CLI flags or TOML configuration.
package profile

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
)

// Profile names.
const (
	NameFull       = "full"
	NameDevPartial = "dev-partial"
	NameTest       = "test"
)

// Provisional circuit-shaping constants compiled into a release. Any change
// produces a new proving system version.
const (
	productionFirstShardSize uint64 = 1
	productionShardSize      uint64 = 1_000_000

	devPartialFRINumQueries = 1

	testFirstShardSize uint64 = 1
	testShardSize      uint64 = 100
	testFRINumQueries         = 2

	defaultLeafArity     = 3
	defaultInternalArity = 6
	defaultRootArity     = 1
)

// Arities holds the child counts of the conglomeration tree's recursion
// programs: the maximum number of shard proofs per leaf node, merged nodes
// per internal node, and merged nodes under the root.
type Arities struct {
	Leaf     int `json:"leaf"`
	Internal int `json:"internal"`
	Root     int `json:"root"`
}

// Validate checks that a defines a valid conglomeration tree: Leaf >= 1,
// Internal >= 2 (so internal merges strictly reduce the node count), and
// 1 <= Root <= Internal.
func (a Arities) Validate() error {
	if a.Leaf < 1 {
		return fmt.Errorf("leaf arity %d must be at least 1", a.Leaf)
	}
	if a.Internal < 2 {
		return fmt.Errorf("internal arity %d must be at least 2", a.Internal)
	}
	if a.Root < 1 || a.Root > a.Internal {
		return fmt.Errorf("root arity %d must be between 1 and internal arity %d", a.Root, a.Internal)
	}
	return nil
}

func defaultArities() Arities {
	return Arities{
		Leaf:     defaultLeafArity,
		Internal: defaultInternalArity,
		Root:     defaultRootArity,
	}
}

// SystemProfile holds every circuit-shaping parameter of one proving mode.
// A nil Shard or Node slice means that stage compiles without a PCS (as in
// dev-partial, which checks traces without commitments and uses a mock merger).
type SystemProfile struct {
	Name           string
	FirstShardSize uint64
	ShardSize      uint64
	Arities        Arities
	Shard          []pcs.Option
	Node           []pcs.Option
	Roots          map[targets.Target][]pcs.Option
}

// Full returns the production proving system profile.
func Full() SystemProfile {
	return SystemProfile{
		Name:           NameFull,
		FirstShardSize: productionFirstShardSize,
		ShardSize:      productionShardSize,
		Arities:        defaultArities(),
		Shard: []pcs.Option{
			pcs.WithRSParams(pcs.RSParamsBlowup2),
			pcs.WithSizeOblivious(),
		},
		Node: []pcs.Option{
			pcs.WithRSParams(pcs.RSParamsBlowup2),
			pcs.WithSizeOblivious(),
		},
		Roots: map[targets.Target][]pcs.Option{
			targets.Zig: {
				pcs.WithRSParams(pcs.RSParamsBlowup2),
				pcs.WithMerkleHash(fri.MerkleHashKoalaBear),
				pcs.WithColumnElision(),
				pcs.WithOptimalMerkleCap(),
			},
			targets.Gnark: {
				pcs.WithRSParams(pcs.RSParamsBlowup2),
				pcs.WithMerkleHash(fri.MerkleHashBNPacked),
			},
		},
	}
}

// DevPartial returns the dev-partial profile: the same shard sizes and arities
// as [Full] so traces split and merge at the same points, no shard or node
// PCS, and the devmode Zig root PCS options.
func DevPartial() SystemProfile {
	return SystemProfile{
		Name:           NameDevPartial,
		FirstShardSize: productionFirstShardSize,
		ShardSize:      productionShardSize,
		Arities:        defaultArities(),
		Roots: map[targets.Target][]pcs.Option{
			targets.Zig: {
				pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
				pcs.WithFRINumQueries(devPartialFRINumQueries),
				pcs.WithMerkleHash(fri.MerkleHashKoalaBear),
				pcs.WithColumnElision(),
				pcs.WithOptimalMerkleCap(),
			},
		},
	}
}

// Test returns the Go-test-only profile: low FRI query count and small shards,
// otherwise the same shape as [Full]. Never exposed via CLI flags or config.
func Test() SystemProfile {
	return SystemProfile{
		Name:           NameTest,
		FirstShardSize: testFirstShardSize,
		ShardSize:      testShardSize,
		Arities:        defaultArities(),
		Shard: []pcs.Option{
			pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
			pcs.WithFRINumQueries(testFRINumQueries),
			pcs.WithSizeOblivious(),
		},
		Node: []pcs.Option{
			pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
			pcs.WithFRINumQueries(testFRINumQueries),
			pcs.WithSizeOblivious(),
		},
		Roots: map[targets.Target][]pcs.Option{
			targets.Zig: {
				pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
				pcs.WithFRINumQueries(testFRINumQueries),
				pcs.WithMerkleHash(fri.MerkleHashKoalaBear),
				pcs.WithColumnElision(),
				pcs.WithOptimalMerkleCap(),
			},
			targets.Gnark: {
				pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
				pcs.WithFRINumQueries(testFRINumQueries),
				pcs.WithMerkleHash(fri.MerkleHashBNPacked),
			},
		},
	}
}

// ForMode returns the compiled-in profile for mode ("full" or "dev-partial").
// Modes without circuits (such as "dev-mock" and "dev-zkvm") and the Go-only
// "test" profile are rejected.
func ForMode(mode string) (SystemProfile, error) {
	switch mode {
	case NameFull:
		return Full(), nil
	case NameDevPartial:
		return DevPartial(), nil
	default:
		return SystemProfile{}, fmt.Errorf("profile: mode %q has no system profile", mode)
	}
}

// IsZero reports whether p is the zero [SystemProfile].
func (p SystemProfile) IsZero() bool {
	return p.Name == "" &&
		p.FirstShardSize == 0 &&
		p.ShardSize == 0 &&
		p.Arities == (Arities{}) &&
		len(p.Shard) == 0 &&
		len(p.Node) == 0 &&
		len(p.Roots) == 0
}

// Sharded reports whether p splits traces into shards.
func (p SystemProfile) Sharded() bool {
	return p.FirstShardSize > 0 && p.ShardSize > 0
}

// ShardingStrategy returns the ZkC static sharding strategy for p, or nil when
// p is unsharded. Panics if only one of FirstShardSize or ShardSize is set;
// call [SystemProfile.Validate] first.
func (p SystemProfile) ShardingStrategy() vm.ShardingStrategy {
	if p.FirstShardSize == 0 && p.ShardSize == 0 {
		return nil
	}
	return vm.NewStaticShardingStrategy(zkcdriver.ShardFunction, p.FirstShardSize, p.ShardSize)
}

func (p SystemProfile) clone() SystemProfile {
	out := p
	if p.Shard != nil {
		out.Shard = slices.Clone(p.Shard)
	}
	if p.Node != nil {
		out.Node = slices.Clone(p.Node)
	}
	if p.Roots != nil {
		out.Roots = make(map[targets.Target][]pcs.Option, len(p.Roots))
		for k, v := range p.Roots {
			out.Roots[k] = slices.Clone(v)
		}
	}
	return out
}

// WithShardSize returns a copy of p with ShardSize set to n. When n is 0, both
// FirstShardSize and ShardSize are cleared (unsharded). When n > 0 and
// FirstShardSize was 0, FirstShardSize is set to 1.
func (p SystemProfile) WithShardSize(n uint64) SystemProfile {
	if n == 0 {
		return p.WithoutSharding()
	}
	first := p.FirstShardSize
	if first == 0 {
		first = productionFirstShardSize
	}
	return p.WithShardSizes(first, n)
}

// WithShardSizes returns a copy of p with FirstShardSize and ShardSize set.
func (p SystemProfile) WithShardSizes(first, rest uint64) SystemProfile {
	out := p.clone()
	out.FirstShardSize = first
	out.ShardSize = rest
	return out
}

// WithoutSharding returns a copy of p with sharding disabled (single-shard
// execution, for Go unit tests).
func (p SystemProfile) WithoutSharding() SystemProfile {
	return p.WithShardSizes(0, 0)
}

// WithArities returns a copy of p with Arities set to a.
func (p SystemProfile) WithArities(a Arities) SystemProfile {
	out := p.clone()
	out.Arities = a
	return out
}

type profileJSON struct {
	FirstShardSize uint64                          `json:"firstShardSize"`
	ShardSize      uint64                          `json:"shardSize"`
	Arities        Arities                         `json:"arities"`
	Shard          *pcs.Settings                   `json:"shard,omitempty"`
	Node           *pcs.Settings                   `json:"node,omitempty"`
	Roots          map[targets.Target]pcs.Settings `json:"roots,omitempty"`
}

func (p SystemProfile) resolveJSON() (profileJSON, error) {
	if (p.FirstShardSize == 0) != (p.ShardSize == 0) {
		return profileJSON{}, fmt.Errorf(
			"profile %q: FirstShardSize (%d) and ShardSize (%d) must both be zero or both non-zero",
			p.Name, p.FirstShardSize, p.ShardSize,
		)
	}
	if err := p.Arities.Validate(); err != nil {
		return profileJSON{}, fmt.Errorf("profile %q arities: %w", p.Name, err)
	}
	out := profileJSON{
		FirstShardSize: p.FirstShardSize,
		ShardSize:      p.ShardSize,
		Arities:        p.Arities,
	}

	if p.Shard != nil {
		s, err := pcs.Resolve(p.Shard...)
		if err != nil {
			return profileJSON{}, fmt.Errorf("profile %q shard PCS: %w", p.Name, err)
		}
		out.Shard = &s
	}
	if p.Node != nil {
		s, err := pcs.Resolve(p.Node...)
		if err != nil {
			return profileJSON{}, fmt.Errorf("profile %q node PCS: %w", p.Name, err)
		}
		out.Node = &s
	}
	if len(p.Roots) > 0 {
		out.Roots = make(map[targets.Target]pcs.Settings, len(p.Roots))

		for target, opts := range p.Roots {
			if !target.Valid() {
				return profileJSON{}, fmt.Errorf("profile %q: unknown verifier target %q", p.Name, target)
			}
			s, err := pcs.Resolve(opts...)
			if err != nil {
				return profileJSON{}, fmt.Errorf("profile %q root %q PCS: %w", p.Name, target, err)
			}
			out.Roots[target] = s
		}
	}
	return out, nil
}

// Validate checks that p's shard sizes, verifier targets, and PCS options are
// internally consistent.
func (p SystemProfile) Validate() error {
	_, err := p.resolveJSON()
	return err
}

// MarshalJSON encodes p into a deterministic, canonical JSON object suitable
// for system manifests and digest computation.
func (p SystemProfile) MarshalJSON() ([]byte, error) {
	j, err := p.resolveJSON()
	if err != nil {
		return nil, err
	}
	return json.Marshal(j)
}

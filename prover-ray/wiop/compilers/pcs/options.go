package pcs

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
)

const (
	merkleCapLabelNone     = "none"
	merkleCapLabelOptimal  = "optimal"
	merkleCapLabelExplicit = "explicit"
)

// Settings is the resolved, canonical PCS configuration produced by [Resolve]
// and recorded on a compiled [wiop.System]. Every field carries its effective
// value with defaults applied, so two option lists that compile the same PCS
// yield equal Settings and identical JSON output regardless of option order or
// explicit vs. default values.
type Settings struct {
	RSBlowup        int            `json:"rsBlowup"`
	FRINumQueries   int            `json:"friNumQueries"`
	MerkleHash      fri.MerkleHash `json:"merkleHash"`
	MerkleCap       string         `json:"merkleCap"`
	MerkleCapHeight uint8          `json:"merkleCapHeight"`
	ColumnElision   bool           `json:"columnElision"`
	ModuleGroups    bool           `json:"moduleGroups"`
	FixedFRIDomain  bool           `json:"fixedFRIDomain"`
}

// compileOptions carries [Settings] alongside the two pre-resolution sentinels
// [merge] needs to tell an explicit default apart from an unset option.
type compileOptions struct {
	Settings
	merkleCap     merkleCapChoice
	merkleHashSet bool
}

// String returns a deterministic, human-readable summary of s.
func (s Settings) String() string {
	return fmt.Sprintf(
		"rsBlowup=%d friNumQueries=%d merkleHash=%s merkleCap=%s(%d) "+
			"columnElision=%t moduleGroups=%t fixedFRIDomain=%t",
		s.RSBlowup, s.FRINumQueries, s.MerkleHash, s.MerkleCap, s.MerkleCapHeight,
		s.ColumnElision, s.ModuleGroups, s.FixedFRIDomain,
	)
}

func (o *compileOptions) validate() error {
	if o.ModuleGroups && o.ColumnElision {
		return fmt.Errorf("pcs: WithModuleGroups conflicts with WithColumnElision")
	}
	if o.ModuleGroups && o.merkleCap.capped() {
		return fmt.Errorf("pcs: WithModuleGroups conflicts with Merkle cap %v", o.merkleCap)
	}
	return nil
}

// finalize validates o and fills every unset field with its PCS default so
// o.Settings holds the canonical effective configuration. Shared by [Resolve]
// and [Compile].
func (o *compileOptions) finalize() error {
	if err := o.validate(); err != nil {
		return err
	}
	if o.FRINumQueries == 0 {
		o.FRINumQueries = defaultFRINumQueries
	}
	if o.RSBlowup == 0 {
		o.RSBlowup = defaultRSBlowup
	}
	o.MerkleCapHeight = o.merkleCap.resolve(o.FRINumQueries)
	switch o.merkleCap.mode {
	case merkleCapOptimal:
		o.MerkleCap = merkleCapLabelOptimal
	case merkleCapExplicit:
		if o.merkleCap.height > 0 {
			o.MerkleCap = merkleCapLabelExplicit
		} else {
			o.MerkleCap = merkleCapLabelNone
		}
	default:
		o.MerkleCap = merkleCapLabelNone
		o.merkleCap = merkleCapChoice{mode: merkleCapExplicit}
	}
	return nil
}

// Resolve evaluates opts against the PCS defaults, validates cross-option
// constraints, and returns the canonical [Settings] that [Compile] would apply.
func Resolve(opts ...Option) (Settings, error) {
	var cfg compileOptions
	for i, opt := range opts {
		if opt == nil {
			return Settings{}, fmt.Errorf("pcs: option %d is nil", i)
		}
		opt(&cfg)
	}
	if err := cfg.finalize(); err != nil {
		return Settings{}, err
	}
	return cfg.Settings, nil
}

package pcs

import "fmt"

const (
	merkleCapLabelNone     = "none"
	merkleCapLabelOptimal  = "optimal"
	merkleCapLabelExplicit = "explicit"
)

// Settings is the resolved, canonical PCS configuration produced by [Resolve].
// Every field carries its effective value with defaults applied, so two option
// lists that compile the same PCS yield equal Settings and identical JSON
// output regardless of option order or explicit vs. default values.
type Settings struct {
	RSBlowup        int    `json:"rsBlowup"`
	FRINumQueries   int    `json:"friNumQueries"`
	MerkleHash      string `json:"merkleHash"`
	MerkleCap       string `json:"merkleCap"`
	MerkleCapHeight uint8  `json:"merkleCapHeight"`
	ColumnElision   bool   `json:"columnElision"`
	ModuleGroups    bool   `json:"moduleGroups"`
	FixedFRIDomain  bool   `json:"fixedFRIDomain"`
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

func validateCompileOptions(cfg compileOptions) error {
	if cfg.moduleGroups && cfg.elisionEnabled {
		return fmt.Errorf("pcs: WithModuleGroups conflicts with WithColumnElision")
	}
	if cfg.moduleGroups && cfg.merkleCap.capped() {
		return fmt.Errorf("pcs: WithModuleGroups conflicts with Merkle cap %v", cfg.merkleCap)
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
	if err := validateCompileOptions(cfg); err != nil {
		return Settings{}, err
	}
	if cfg.friNumQueries == 0 {
		cfg.friNumQueries = defaultFRINumQueries
	}
	if cfg.rsBlowup == 0 {
		cfg.rsBlowup = defaultRSBlowup
	}

	capLabel := merkleCapLabelNone
	switch cfg.merkleCap.mode {
	case merkleCapOptimal:
		capLabel = merkleCapLabelOptimal
	case merkleCapExplicit:
		if cfg.merkleCap.height > 0 {
			capLabel = merkleCapLabelExplicit
		}
	}

	return Settings{
		RSBlowup:        cfg.rsBlowup,
		FRINumQueries:   cfg.friNumQueries,
		MerkleHash:      cfg.merkleHash.String(),
		MerkleCap:       capLabel,
		MerkleCapHeight: cfg.merkleCap.resolve(cfg.friNumQueries),
		ColumnElision:   cfg.elisionEnabled,
		ModuleGroups:    cfg.moduleGroups,
		FixedFRIDomain:  cfg.fixedFRIDomain,
	}, nil
}

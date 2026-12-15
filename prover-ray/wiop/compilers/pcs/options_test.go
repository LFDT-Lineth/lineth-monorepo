package pcs

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResolve_CoversAllCompileOptions fails when a new field is added to
// compileOptions without updating Settings and Resolve.
func TestResolve_CoversAllCompileOptions(t *testing.T) {
	// compileOptions has 8 fields: friNumQueries, rsBlowup, merkleCap,
	// elisionEnabled, moduleGroups, fixedFRIDomain, merkleHash, merkleHashSet.
	// Update Settings, Resolve, and TestResolve_EveryOptionChangesOutput when
	// adding a new PCS option.
	require.Equal(t, 3, reflect.TypeFor[compileOptions]().NumField(),
		"compileOptions field count changed; move new options into Settings or update finalize")
	require.Equal(t, 8, reflect.TypeFor[Settings]().NumField(),
		"Settings field count changed; update finalize, String, and tests")

}

func TestResolve_DefaultsAndInvariance(t *testing.T) {
	def, err := Resolve()
	require.NoError(t, err)
	assert.Equal(t, Settings{
		RSBlowup:        defaultRSBlowup,
		FRINumQueries:   defaultFRINumQueries,
		MerkleHash:      fri.MerkleHashKoalaBear,
		MerkleCap:       merkleCapLabelNone,
		MerkleCapHeight: 0,
		ColumnElision:   false,
		ModuleGroups:    false,
		FixedFRIDomain:  false,
	}, def)

	// Explicit defaults resolve identically to omitted options.
	explicitDef, err := Resolve(
		WithRSBlowup(defaultRSBlowup),
		WithFRINumQueries(defaultFRINumQueries),
		WithMerkleHash(fri.MerkleHashKoalaBear),
		WithMerkleCapHeight(0),
	)
	require.NoError(t, err)
	assert.Equal(t, def, explicitDef)

	// Option order does not change resolved settings or JSON output.
	a, err := Resolve(WithRSBlowup(4), WithFRINumQueries(10), WithColumnElision(), WithOptimalMerkleCap())
	require.NoError(t, err)
	b, err := Resolve(WithOptimalMerkleCap(), WithColumnElision(), WithFRINumQueries(10), WithRSBlowup(4))
	require.NoError(t, err)
	assert.Equal(t, a, b)

	ja, err := json.Marshal(a)
	require.NoError(t, err)
	jb, err := json.Marshal(b)
	require.NoError(t, err)
	assert.Equal(t, ja, jb)
	assert.Equal(t, a.String(), b.String())

	// WithSizeOblivious equals WithModuleGroups + WithFixedFRIDomain.
	so, err := Resolve(WithSizeOblivious())
	require.NoError(t, err)
	split, err := Resolve(WithModuleGroups(), WithFixedFRIDomain())
	require.NoError(t, err)
	assert.Equal(t, so, split)
}

func TestResolve_EveryOptionChangesOutput(t *testing.T) {
	base, err := Resolve()
	require.NoError(t, err)
	baseJSON, err := json.Marshal(base)
	require.NoError(t, err)

	cases := map[string][]Option{
		"rsBlowup":          {WithRSBlowup(4)},
		"friNumQueries":     {WithFRINumQueries(10)},
		"merkleHash":        {WithMerkleHash(fri.MerkleHashBNPacked)},
		"optimalMerkleCap":  {WithOptimalMerkleCap()},
		"explicitMerkleCap": {WithMerkleCapHeight(4)},
		"columnElision":     {WithColumnElision()},
		"moduleGroups":      {WithModuleGroups()},
		"fixedFRIDomain":    {WithFixedFRIDomain()},
		"sizeOblivious":     {WithSizeOblivious()},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := Resolve(opts...)
			require.NoError(t, err)
			assert.NotEqual(t, base, got)
			assert.NotEqual(t, base.String(), got.String())
			gotJSON, err := json.Marshal(got)
			require.NoError(t, err)
			assert.NotEqual(t, baseJSON, gotJSON)
		})
	}
}

func TestResolve_MatchesCompiledSystem(t *testing.T) {
	cases := map[string][]Option{
		"defaults":       nil,
		"zig-like":       {WithRSBlowup(2), WithFRINumQueries(2), WithColumnElision(), WithOptimalMerkleCap()},
		"gnark-like":     {WithRSBlowup(4), WithFRINumQueries(3), WithMerkleHash(fri.MerkleHashBNPacked)},
		"explicit-cap":   {WithFRINumQueries(4), WithMerkleCapHeight(3)},
		"size-oblivious": {WithFRINumQueries(2), WithSizeOblivious()},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			s, err := Resolve(opts...)
			require.NoError(t, err)

			sys, _, _ := newPCSTestSystem()
			Compile(sys, opts...)

			assert.Equal(t, RSBlowup(sys), s.RSBlowup)
			assert.Equal(t, FRINumQueries(sys), s.FRINumQueries)
			assert.Equal(t, MerkleHash(sys), s.MerkleHash)

			assert.Equal(t, MerkleCapHeight(sys), int(s.MerkleCapHeight))
			assert.Equal(t, FRIFixedDomain(sys), s.FixedFRIDomain)
		})
	}
}

func TestResolve_RejectsInvalid(t *testing.T) {
	const wantCapErr = "Merkle cap"
	cases := map[string]struct {
		opts    []Option
		wantErr string
	}{
		"nil option":              {[]Option{nil}, "option 0 is nil"},
		"groups + elision":        {[]Option{WithModuleGroups(), WithColumnElision()}, "WithColumnElision"},
		"groups + optimal cap":    {[]Option{WithModuleGroups(), WithOptimalMerkleCap()}, wantCapErr},
		"groups + explicit cap":   {[]Option{WithModuleGroups(), WithMerkleCapHeight(2)}, wantCapErr},
		"sizeOblivious + elision": {[]Option{WithSizeOblivious(), WithColumnElision()}, "WithColumnElision"},
		"sizeOblivious + cap":     {[]Option{WithSizeOblivious(), WithOptimalMerkleCap()}, wantCapErr},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Resolve(tc.opts...)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestWithRSParams(t *testing.T) {
	def, err := Resolve()
	require.NoError(t, err)
	b2, err := Resolve(WithRSParams(RSParamsBlowup2))
	require.NoError(t, err)
	assert.Equal(t, def, b2, "RSParamsBlowup2 must match PCS defaults")

	for _, p := range StandardRSParams() {
		t.Run(p.Name(), func(t *testing.T) {
			viaParams, err := Resolve(p.Option())
			require.NoError(t, err)
			viaSeparate, err := Resolve(WithRSBlowup(p.Blowup), WithFRINumQueries(p.NumQueries))
			require.NoError(t, err)
			assert.Equal(t, viaSeparate, viaParams)
			assert.Equal(t, p.Blowup, viaParams.RSBlowup)
			assert.Equal(t, p.NumQueries, viaParams.FRINumQueries)
		})
	}
}

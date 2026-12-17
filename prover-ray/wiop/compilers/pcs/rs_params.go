package pcs

import "fmt"

// RSParams pairs a Reed-Solomon blowup factor with the FRI query count
// targeting 128-bit FRI soundness (computed via soundcalc).
//
// The 128 bits cover FRI soundness only; the Merkle hash also bounds the
// overall security (see [defaultFRINumQueries]).
type RSParams struct {
	Blowup     int
	NumQueries int
}

// Standard 128-bit FRI soundness pairings across supported RS blowup factors.
var (
	RSParamsBlowup2  = RSParams{Blowup: defaultRSBlowup, NumQueries: defaultFRINumQueries}
	RSParamsBlowup4  = RSParams{Blowup: 4, NumQueries: 115}
	RSParamsBlowup8  = RSParams{Blowup: 8, NumQueries: 77}
	RSParamsBlowup16 = RSParams{Blowup: 16, NumQueries: 58}
)

// StandardRSParams returns the standard equal-security RS blowup/query
// pairings in ascending blowup order.
func StandardRSParams() []RSParams {
	return []RSParams{
		RSParamsBlowup2,
		RSParamsBlowup4,
		RSParamsBlowup8,
		RSParamsBlowup16,
	}
}

// Name returns a human- and benchmark-friendly label for p.
func (p RSParams) Name() string {
	return fmt.Sprintf("blowup=%d/queries=%d", p.Blowup, p.NumQueries)
}

// Option returns an [Option] applying both p.Blowup and p.NumQueries.
func (p RSParams) Option() Option {
	return WithRSParams(p)
}

// WithRSParams sets both the Reed-Solomon blowup and the FRI query count from
// p. It is equivalent to passing [WithRSBlowup](p.Blowup) and
// [WithFRINumQueries](p.NumQueries).
func WithRSParams(p RSParams) Option {
	blowupOpt := WithRSBlowup(p.Blowup)
	queriesOpt := WithFRINumQueries(p.NumQueries)
	return func(o *compileOptions) {
		blowupOpt(o)
		queriesOpt(o)
	}
}

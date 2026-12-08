package zkcdriver_test

// Size harness for the BN254 PLONK wrapper of the recursion root (issue
// #4678). It only compiles: the wrapper's shape depends on the compiled root
// system alone, so no witness or proof is needed. It is meant to live only in
// the PR branches that measure an optimization, not in main.
//
// Env vars:
//
//	PROVER_RAY_WRAPPER_SIZE=1  enable (otherwise skipped, so CI does not run it)
//	SHAPE=chain|conglo         pipeline A (arities 1/1/1) or B (3/6×3/6)
//	BLOWUP, QUERIES            FRI parameters of the inner layers (default 2/229)
//	ROOT_BLOWUP, ROOT_QUERIES  FRI parameters of the root (default: inner ones)
//	ROOT_ARITY                 children of the root, conglo only (default 6, as
//	                           node.RootArity)
//	PROF_DIR                   if set, write a gnark/profile of the compile there
//
// Example, from prover-ray/:
//
//	PROVER_RAY_WRAPPER_SIZE=1 SHAPE=chain ROOT_QUERIES=4 go test ./zkcdriver -run TestWrapperSize -v -timeout 0

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/profile"
	"github.com/stretchr/testify/require"
)

func wrapperSizeEnvInt(t *testing.T, name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	require.NoError(t, err, name)
	return n
}

var wrapperSizeTagSuffix = regexp.MustCompile(`^(.*)_(\d+)$`)

// wrapperSizeForwardPublics re-exposes every public input of child, with its tag.
func wrapperSizeForwardPublics(m *recursion.Machine, v *recursion.Verifier, child *wiop.System) {
	for i, c := range child.PublicInputs {
		tag, _ := wiop.PublicInputTagOf(c)
		base, idx := string(tag), 0
		if s := wrapperSizeTagSuffix.FindStringSubmatch(base); s != nil {
			base = s[1]
			idx, _ = strconv.Atoi(s[2])
		}
		kind := recursion.KindScalar
		if c.IsExtension() {
			kind = recursion.KindE6
		}
		m.Public(v.PublicInput(i), kind, wiop.PublicInputTag(base), idx)
	}
}

// wrapperSizeLogShape logs the stable, greppable shape line of a layer.
func wrapperSizeLogShape(t *testing.T, name string, sys *wiop.System) {
	columns, maxHeight := 0, 0
	for _, r := range sys.Rounds {
		columns += len(r.Columns)
		for _, c := range r.Columns {
			if !c.Module.IsDynamic() && c.Module.IsSized() {
				maxHeight = max(maxHeight, c.Module.Size())
			}
		}
	}
	t.Logf("[%s] modules=%d columns=%d max-height=2^%d", name, len(sys.Modules), columns,
		int(math.Log2(float64(max(maxHeight, 1)))))
}

// wrapperSizeLayer builds a machine verifying arity proofs of child
// (forwarding the public inputs of the first one) and compiles it.
func wrapperSizeLayer(t *testing.T, name string, child *wiop.System, arity int, opts ...compilers.Option) *wiop.System {
	m := &recursion.Machine{}
	for k := range arity {
		v, err := recursion.NewVerifier(m, child)
		require.NoError(t, err, name)
		if k == 0 {
			wrapperSizeForwardPublics(m, v, child)
		}
	}
	p, err := m.Compile(opts...)
	require.NoError(t, err, name)
	wrapperSizeLogShape(t, name, p.Sys)
	return p.Sys
}

func TestWrapperSize(t *testing.T) {
	if os.Getenv("PROVER_RAY_WRAPPER_SIZE") == "" {
		t.Skip("set PROVER_RAY_WRAPPER_SIZE=1")
	}
	shape := os.Getenv("SHAPE")
	if shape == "" {
		shape = "chain"
	}
	blowup := wrapperSizeEnvInt(t, "BLOWUP", 2)
	queries := wrapperSizeEnvInt(t, "QUERIES", 229)
	rootBlowup := wrapperSizeEnvInt(t, "ROOT_BLOWUP", blowup)
	rootQueries := wrapperSizeEnvInt(t, "ROOT_QUERIES", queries)
	rootArity := wrapperSizeEnvInt(t, "ROOT_ARITY", 6)
	if shape == "chain" {
		rootArity = 1
	}
	require.Positive(t, rootArity, "ROOT_ARITY")
	t.Logf("[config] shape=%s blowup=%d queries=%d root-blowup=%d root-queries=%d root-arity=%d",
		shape, blowup, queries, rootBlowup, rootQueries, rootArity)

	friOpts := []pcs.Option{pcs.WithRSBlowup(blowup), pcs.WithFRINumQueries(queries)}
	oblivious := compilers.ConfigurePCS(append([]pcs.Option{pcs.WithSizeOblivious()}, friOpts...)...)
	rootOpts := compilers.ConfigurePCS(
		pcs.WithRSBlowup(rootBlowup), pcs.WithFRINumQueries(rootQueries), pcs.WithMerkleHash(fri.MerkleHashBNPacked))

	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err, "load embedded compiled binary")
	raw, err := binf.MarshalBinary()
	require.NoError(t, err, "marshal compiled binary")
	r5 := wiop.NewSystemf("r5")
	r5.NewRound()
	zkcdriver.NewZkCDriver(r5, zkcdriver.Settings{TraceRound: 1, ShardSize: 1 << 20}, bytes.NewReader(raw))
	risc5.RegisterPublicInputs(r5)
	require.NoError(t, compilers.CompileFull(r5,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()), oblivious))
	wrapperSizeLogShape(t, "r5", r5)

	// WORKAROUND (issue #4678): recursion.Verifier does not support
	// risc5.ProgramVKChecker yet. The check is one octuplet equality, so it
	// does not change the wrapper size. Remove once the verifier supports it.
	for _, r := range r5.Rounds {
		kept := r.VerifierActions[:0]
		for _, a := range r.VerifierActions {
			if _, ok := a.(*risc5.ProgramVKChecker); !ok {
				kept = append(kept, a)
			}
		}
		r.VerifierActions = kept
	}

	var root *wiop.System
	switch shape {
	case "chain":
		leaf := wrapperSizeLayer(t, "leaf", r5, 1, compilers.ConfigurePCS(friOpts...))
		internal := wrapperSizeLayer(t, "internal", leaf, 1, compilers.ConfigurePCS(friOpts...))
		root = wrapperSizeLayer(t, "root", internal, 1, rootOpts)
	case "conglo":
		leaf := wrapperSizeLayer(t, "leaf", r5, 3, oblivious)
		internal := wrapperSizeLayer(t, "internal-1", leaf, 6, oblivious)
		for i := 2; i <= 3; i++ {
			internal = wrapperSizeLayer(t, fmt.Sprintf("internal-%d", i), internal, 6, oblivious)
		}
		root = wrapperSizeLayer(t, "root", internal, rootArity, rootOpts)
	default:
		t.Fatalf("unknown SHAPE %q, want chain or conglo", shape)
	}

	var prof *profile.Profile
	if dir := os.Getenv("PROF_DIR"); dir != "" {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		path := filepath.Join(dir, fmt.Sprintf("wrapper-%s-a%d-b%d-q%d.pprof", shape, rootArity, rootBlowup, rootQueries))
		prof = profile.Start(profile.WithPath(path))
	}
	start := time.Now()
	circ := wiop.AllocateWrapperCircuit(root, risc5.GuestPublicOutputsPI, risc5.ProgramVKPI)
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, circ)
	if prof != nil {
		prof.Stop()
	}
	require.NoError(t, err, "compile wrapper circuit")
	n := ccs.GetNbConstraints()
	t.Logf("[gnark] PLONK constraints=%d (2^%.2f) compile=%v", n, math.Log2(float64(n)), time.Since(start))
}

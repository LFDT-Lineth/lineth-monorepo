package backend

import (
	"bytes"
	"math"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/test/unsafekzg"
	"github.com/stretchr/testify/require"
)

// TestZZRootBlowup (local only): shard (b2/q229) -> level 1 (recursion over
// the shard, production PCS) -> level 2 (recursion over level 1, the root
// proxy, PCS from ROOT_BLOWUP/ROOT_QUERIES) -> BN254 gnark verifier circuit of
// the level-2 proof. ROOT_PLONK=1 also runs the PLONK setup and prove.
func TestZZRootBlowup(t *testing.T) {
	core, id, blocks := realGuestCore(t)
	reps := envInt(t, "RECURSION_REPS", 2)

	// Shard, size-oblivious, b2/q229.
	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: core.cfg.ShardSize}, bytes.NewReader(bin))
	risc5.RegisterGuestPublicOutputs(sys)
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		compilers.ConfigurePCS(pcs.WithSizeOblivious()),
	))
	core.sys, core.driver = sys, driver
	g, err := core.loadGuest(id)
	require.NoError(t, err)
	payload, err := os.ReadFile(blockPath(blocks[0]))
	require.NoError(t, err)
	inputs, err := core.encodeGuestInputs(Job{Payload: payload}, g)
	require.NoError(t, err)
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	shard, err := traceShard(lazy, 1)
	require.NoError(t, err)
	proof0, pub0 := sys.Prove(func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard, field.Octuplet{}) })
	require.NoError(t, sys.Verify(proof0, pub0))
	shard = zkcdriver.Shard{}
	runtime.GC()

	// Level 1: production PCS.
	m1 := &recursion.Machine{}
	v1, err := recursion.NewVerifier(m1, sys)
	require.NoError(t, err)
	p1, err := m1.Compile()
	require.NoError(t, err)
	in1, err := v1.Inputs(proof0, pub0)
	require.NoError(t, err)
	r1, err := p1.Execute(in1)
	require.NoError(t, err)
	proof1, pub1 := p1.Prove(r1)
	require.NoError(t, p1.Verify(proof1, pub1))
	t.Logf("level 1 (production PCS):")
	logModules(t, p1.Sys)

	// Level 2: the root proxy.
	var rootPCS []pcs.Option
	if b := envInt(t, "ROOT_BLOWUP", 0); b != 0 {
		rootPCS = append(rootPCS, pcs.WithRSBlowup(b))
	}
	if q := envInt(t, "ROOT_QUERIES", 0); q != 0 {
		rootPCS = append(rootPCS, pcs.WithFRINumQueries(q))
	}
	var rootOpts []compilers.Option
	if len(rootPCS) > 0 {
		rootOpts = append(rootOpts, compilers.ConfigurePCS(rootPCS...))
	}
	m2 := &recursion.Machine{}
	v2, err := recursion.NewVerifier(m2, p1.Sys)
	require.NoError(t, err)
	p2, err := m2.Compile(rootOpts...)
	require.NoError(t, err)
	t.Logf("level 2 (root, blowup %d queries %d; 0 = production):", envInt(t, "ROOT_BLOWUP", 0), envInt(t, "ROOT_QUERIES", 0))
	logModules(t, p2.Sys)
	in2, err := v2.Inputs(proof1, pub1)
	require.NoError(t, err)
	var proof2 wiop.Proof
	var pub2 wiop.PublicInput
	for rep := range reps + 1 {
		runtime.GC()
		start := time.Now()
		r2, err := p2.Execute(in2)
		require.NoError(t, err)
		tExec := since(start)
		start = time.Now()
		proof2, pub2 = p2.Prove(r2)
		tProve := since(start)
		start = time.Now()
		require.NoError(t, p2.Verify(proof2, pub2))
		t.Logf("ROOT rep %d: execute %s  prove %s  verify %s", rep, tExec, tProve, since(start))
	}

	// Final wrap: the BN254 gnark verifier circuit of the root proof.
	runtime.GC()
	start := time.Now()
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, wiop.AllocateVerifierCircuit(p2.Sys))
	require.NoError(t, err)
	t.Logf("WRAP BN254 PLONK constraints %d (2^%.2f), public %d, compiled in %s",
		ccs.GetNbConstraints(), log2f(ccs.GetNbConstraints()), ccs.GetNbPublicVariables(), since(start))
	assignment := wiop.AllocateVerifierCircuit(p2.Sys).AssignVerifierCircuit(proof2, pub2)
	w, err := frontend.NewWitness(assignment, ecc.BN254.ScalarField())
	require.NoError(t, err)
	start = time.Now()
	require.NoError(t, ccs.IsSolved(w))
	t.Logf("WRAP solved in %s", since(start))

	if os.Getenv("ROOT_PLONK") == "" {
		return
	}
	start = time.Now()
	srs, srsL, err := unsafekzg.NewSRS(ccs)
	require.NoError(t, err)
	pk, vk, err := plonk.Setup(ccs, srs, srsL)
	require.NoError(t, err)
	t.Logf("WRAP PLONK setup %s", since(start))
	start = time.Now()
	pproof, err := plonk.Prove(ccs, pk, w)
	require.NoError(t, err)
	t.Logf("WRAP PLONK prove %s", since(start))
	pw, err := w.Public()
	require.NoError(t, err)
	require.NoError(t, plonk.Verify(pproof, vk, pw))
}

func log2f(n int) float64 { return math.Log2(float64(n)) }

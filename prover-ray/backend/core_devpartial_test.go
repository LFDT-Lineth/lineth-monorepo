package backend

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// devmodeImage is the devmode proof image the dev modes must return for the
// guest output hash and the guest's Program ID: the hash bytes and the limbs of
// its dev program VK as the public inputs.
func devmodeImage(t *testing.T, hash []byte, programID [32]byte) []byte {
	t.Helper()
	sys, err := devmode.NewSystem()
	require.NoError(t, err)
	pub := make(wiop.PublicInput, 0, devmode.NumPublicInputs)
	for _, b := range hash {
		var e field.Element
		e.SetUint64(uint64(b))
		pub = append(pub, field.ElemFromBase(e))
	}
	for _, limb := range devProgramVK(programID) {
		pub = append(pub, field.ElemFromBase(limb))
	}
	proof, pub, err := devmode.Prove(sys, pub)
	require.NoError(t, err)
	img, err := devmode.Encode(sys, proof, pub, devmode.GuestBase)
	require.NoError(t, err)
	return img
}

// TestNewDevPartial_RAMIsPaged checks that the RAM stays paged after the
// constraints are encoded and decoded. A flat RAM copies the whole memory at
// each sharding checkpoint (zkc #2345).
func TestNewDevPartial_RAMIsPaged(t *testing.T) {
	c, err := New(Config{
		Mode:      ProverModeDevPartial,
		GuestsDir: t.TempDir(),
		Profile:   profile.DevPartial().WithShardSize(devPartialShardSize),
	})
	require.NoError(t, err)
	for name, prog := range map[string]func() bool{
		"execution": func() bool { return ramIsPaged(c.driver.BinaryFile.ExecutionProgram()) },
		"tracing":   func() bool { return ramIsPaged(c.driver.BinaryFile.TracingProgram()) },
	} {
		assert.True(t, prog(), "%s program: ram should be paged", name)
	}
}

// ramIsPaged reports whether the memory named ram of prog is paged.
func ramIsPaged[W vm.Word[W]](prog vm.Program[W]) bool {
	for _, m := range prog.Modules() {
		if mem, ok := m.(*vm.Memory[W]); ok && mem.Name() == "ram" {
			return mem.IsPaged()
		}
	}
	return false
}

// devPartialJob is an l2-execution job of guest id.
func devPartialJob(id [32]byte) Job {
	return Job{ID: "dev-partial", Type: ProofTypeL2Execution, GuestProgramID: id}
}

// TestProveDevPartial runs dev-partial on guests that write a given output: it checks
// the trace and returns the output and a devmode proof of the output hash.
func TestProveDevPartial(t *testing.T) {
	hash, framed := referenceFrame(t)
	badHash := slices.Clone(hash)
	badHash[0] ^= 0xff

	dir := t.TempDir()
	valid := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	wrongHash := writeGuest(t, dir, minimal_elf.OutputAndLogELF(badHash, framed))

	c, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: dir})
	require.NoError(t, err)
	prove := func(id [32]byte) Result {
		return c.Prove(context.Background(), devPartialJob(id))
	}

	t.Run("valid output", func(t *testing.T) {
		result := prove(valid)
		require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
		assert.Equal(t, slices.Concat(hash, framed), result.GuestOutput, "the guest output should be returned for the response")
		assert.Equal(t, devmodeImage(t, hash, valid), result.ProofBytes, "the proof should be a devmode proof of the output hash")
		assert.Equal(t, field.OctupletToBytes(devProgramVK(valid)), result.ProgramVK,
			"the VK should be the one in the devmode proof, the guest's dev program VK")
	})

	t.Run("hash does not match the frame", func(t *testing.T) {
		result := prove(wrongHash)
		assert.Equal(t, ResultStatusFailed, result.Status)
		assert.ErrorContains(t, result.Err, "hash does not match")
	})

	testProveRollup(t, ProverModeDevPartial)
	testProveAggregation(t, ProverModeDevPartial)
}

func TestNew_DevPartialNeedsGuestsDir(t *testing.T) {
	_, err := New(Config{Mode: ProverModeDevPartial})
	assert.ErrorContains(t, err, "guests folder must be set")
}

// TestDevmodePublicInputs checks that the traced guest output hash must equal
// the executed one.
func TestDevmodePublicInputs(t *testing.T) {
	c, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: t.TempDir()})
	require.NoError(t, err)
	pub := make(wiop.PublicInput, len(c.sys.PublicInputs))
	for i := range pub {
		pub[i] = field.ElemFromBase(field.Element{})
	}

	vk := devProgramVK([32]byte{31: 1})
	got, err := c.devmodePublicInputs(pub, make([]byte, guestOutputHashSize), vk)
	require.NoError(t, err)
	require.Len(t, got, devmode.NumPublicInputs)
	for i, limb := range vk {
		assert.Equal(t, field.ElemFromBase(limb), got[guestOutputHashSize+i], "VK cell %d should hold the dev program VK", i)
	}

	hash := make([]byte, guestOutputHashSize)
	hash[3] = 1
	_, err = c.devmodePublicInputs(pub, hash, vk)
	assert.ErrorContains(t, err, "traced guest output byte 3")
}

// TestNewDevPartial_OnlyEvaluationsLeft checks that dev-partial runs every
// compiler pass but the PCS, as full does: the only queries left are the
// evaluations the PCS would open, which the check runs in the clear.
func TestNewDevPartial_OnlyEvaluationsLeft(t *testing.T) {
	for _, shardSize := range []uint64{0, devPartialShardSize} {
		c, err := New(Config{
			Mode:      ProverModeDevPartial,
			GuestsDir: t.TempDir(),
			Profile:   profile.DevPartial().WithShardSize(shardSize),
		})
		require.NoError(t, err)
		queries := c.sys.UnreducedQueries()
		require.NotEmpty(t, queries)
		for _, q := range queries {
			if _, ok := q.(*wiop.LagrangeEval); !ok {
				t.Errorf("shard size %d: %T at %s is not compiled", shardSize, q, q.Context().Path())
			}
		}
	}
}

// devPartialShardSize splits the trace of the OutputAndLogELF guest into 2 shards.
const devPartialShardSize = 500

// TestProveDevPartial_Sharded checks that dev-partial checks a sharded trace shard by
// shard, merges the shards with the mock merger and returns what it returns
// without sharding.
func TestProveDevPartial_Sharded(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	job := devPartialJob(id)

	unsharded, err := New(Config{
		Mode:      ProverModeDevPartial,
		GuestsDir: dir,
		Profile:   profile.DevPartial().WithoutSharding(),
	})
	require.NoError(t, err)
	want := unsharded.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, want.Status, "prove err: %v", want.Err)

	c, err := New(Config{
		Mode:      ProverModeDevPartial,
		GuestsDir: dir,
		Profile:   profile.DevPartial().WithShardSize(devPartialShardSize),
	})
	require.NoError(t, err)
	got := c.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, got.Status, "prove err: %v", got.Err)
	assert.Equal(t, want, got, "sharding should not change the result")
}

// TestProveDevPartial_GoGen checks that a sharded dev-partial Core runs the
// tracing fast pass with gogen when gogen is on, and returns what it returns
// with the interpreter.
func TestProveDevPartial_GoGen(t *testing.T) {
	_, err := exec.LookPath("go")
	require.NoError(t, err, "the Go toolchain should be on PATH to run gogen")
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	job := devPartialJob(id)
	core := func(gogen bool) *Core {
		c, err := New(Config{
			Mode:      ProverModeDevPartial,
			GuestsDir: dir,
			Profile:   profile.DevPartial().WithShardSize(devPartialShardSize),
			GoGen:     gogen,
		})
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, c.Close()) })
		return c
	}
	interpreter, generated := core(false), core(true)
	require.True(t, generated.driver.TracingConfig.GoGen().HasValue(), "the tracing fast pass should run with gogen")

	want := interpreter.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, want.Status, "interpreter err: %v", want.Err)
	got := generated.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, got.Status, "gogen err: %v", got.Err)
	assert.Equal(t, want, got, "gogen should not change the result")
}

// parallelShardSize splits the test guest into enough shards for several
// workers.
const parallelShardSize = 100

// parallelCore is a sharded dev-partial core for guest id checking workers
// shards at a time. It checks that the trace has more shards than workers.
func parallelCore(t *testing.T, dir string, id [32]byte, workers int) *Core {
	t.Helper()
	c, err := New(Config{
		Mode:         ProverModeDevPartial,
		GuestsDir:    dir,
		Profile:      profile.DevPartial().WithShardSize(parallelShardSize),
		ShardWorkers: workers,
	})
	require.NoError(t, err)
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)
	lazyTrace, err := c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	require.Greater(t, lazyTrace.Len(), uint(workers), "the trace should have more shards than workers")
	return c
}

// TestProveDevPartial_ParallelShards checks that checking several shards at a
// time gives the result of checking them one at a time, with at most
// ShardWorkers shards at once.
func TestProveDevPartial_ParallelShards(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	job := devPartialJob(id)

	want := parallelCore(t, dir, id, 1).Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, want.Status, "prove err: %v", want.Err)

	c := parallelCore(t, dir, id, 4)
	// Count the shards checked at the same time.
	var (
		mu            sync.Mutex
		running, most int
	)
	tamperAfterTrace(t, c).f = func(*wiop.Runtime) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		// Longer than the spread of the shard arrivals, about 1.5 s: with no
		// limit every shard overlaps.
		time.Sleep(2 * time.Second)
		mu.Lock()
		running--
		mu.Unlock()
	}
	got := c.Prove(context.Background(), job)
	require.Equal(t, ResultStatusOK, got.Status, "prove err: %v", got.Err)
	assert.Equal(t, want, got, "the number of workers should not change the result")
	assert.LessOrEqual(t, most, 4, "at most ShardWorkers shards should be checked at once")
	assert.Greater(t, most, 1, "the shards should be checked in parallel")
}

// TestProveDevPartial_ParallelShards_BrokenConstraint checks that a shard
// breaking a constraint still fails the job when shards are checked in
// parallel.
func TestProveDevPartial_ParallelShards_BrokenConstraint(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c := parallelCore(t, dir, id, 4)
	inv := interpreterColumn(t, c, "(inv ")
	tamper := tamperAfterTrace(t, c)
	var tampered atomic.Bool
	tamper.f = func(rt *wiop.Runtime) {
		if setInterpreterRows(rt, []*wiop.Column{inv}, func(rows []field.Element, row int) {
			one := field.One()
			rows[row].Add(&rows[row], &one)
		}) {
			tampered.Store(true)
		}
	}

	result := c.Prove(context.Background(), devPartialJob(id))
	require.True(t, tampered.Load(), "at least one shard must have been tampered")
	assert.Equal(t, ResultStatusFailed, result.Status)
	assert.ErrorContains(t, result.Err, "global quotient check failed")
}

// TestRunProve_ParallelShards_Cancelled checks that a cancelled context stops
// a parallel run before any shard.
func TestRunProve_ParallelShards_Cancelled(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c := parallelCore(t, dir, id, 4)
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err = c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, nil, targets.Zig)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "before shard 0")
}

// TestProveShards_CancelledWhileProving checks that a shard proved after the
// job was cancelled is not merged, and that the run fails rather than succeed
// without it.
func TestProveShards_CancelledWhileProving(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c := parallelCore(t, dir, id, 1)
	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(devPartialJob(id), g)
	require.NoError(t, err)
	lazyTrace, err := c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tamper := tamperAfterTrace(t, c)
	tamper.f = func(*wiop.Runtime) { cancel() } // the job is cancelled while shard 0 is proved
	reducer := conglomeration.NewReducer(c.merger, 1)

	err = c.proveShards(ctx, lazyTrace, []uint{0}, reducer)
	require.ErrorIs(t, err, context.Canceled, "the run should fail, not succeed without shard 0")
	require.ErrorContains(t, err, "after shard 0", "the error should say shard 0 was proved, then dropped")
	_, err = reducer.Close(nil)
	require.ErrorContains(t, err, "no node was added", "shard 0 should not be merged")
}

// TestProveDevPartial_Sharded_UnbalancedBus checks that with sharding, where no
// shard checks its own message bus, dev-partial still rejects a trace that
// unbalances the bus: the mock merger checks it across the shards.
func TestProveDevPartial_Sharded_UnbalancedBus(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c, err := New(Config{
		Mode:      ProverModeDevPartial,
		GuestsDir: dir,
		Profile:   profile.DevPartial().WithShardSize(devPartialShardSize),
	})
	require.NoError(t, err)
	interpreter := interpreterColumns(t, c)
	mailbox := mailboxPermutation(t, c)
	tamper := tamperAfterTrace(t, c)
	var tampered atomic.Bool
	tamper.f = func(rt *wiop.Runtime) {
		if setInterpreterRows(rt, interpreter, func(rows []field.Element, row int) { rows[row] = rows[row-1] }) {
			redeliverMailbox(t, rt, mailbox)
			tampered.Store(true)
		}
	}

	result := c.Prove(context.Background(), devPartialJob(id))
	require.True(t, tampered.Load(), "at least one shard must have been tampered")
	assert.Equal(t, ResultStatusFailed, result.Status)
	assert.ErrorContains(t, result.Err, "does not balance across the shards")
}

// interpreterColumns returns the trace columns of the interpreter module.
func interpreterColumns(t *testing.T, c *Core) []*wiop.Column {
	t.Helper()
	var interpreter []*wiop.Column
	for _, col := range c.sys.Rounds[1].Columns {
		if strings.HasPrefix(col.Context.Path(), wiopSystemName+"/module-interpreter/column-") {
			interpreter = append(interpreter, col)
		}
	}
	require.NotEmpty(t, interpreter, "the interpreter module should have trace columns")
	return interpreter
}

// interpreterColumn returns the first interpreter trace column whose name
// starts with name.
func interpreterColumn(t *testing.T, c *Core, name string) *wiop.Column {
	t.Helper()
	for _, col := range interpreterColumns(t, c) {
		if strings.Contains(col.Context.Path(), "/column-"+name) {
			return col
		}
	}
	require.FailNow(t, "no interpreter column "+name)
	return nil
}

// setInterpreterRows overrides the interpreter columns with edit applied to
// their rows, at a row that differs from the one before. It returns false when
// every row is identical (as in a 1-cycle shard 0 padded to the minimum module
// height).
func setInterpreterRows(rt *wiop.Runtime, interpreter []*wiop.Column, edit func(rows []field.Element, row int)) bool {
	row := -1
	for _, col := range interpreter {
		rows := rt.GetColumnAssignment(col).Plain.AsBase()
		for k := 1; k < len(rows) && row < 0; k++ {
			if rows[k] != rows[k-1] {
				row = k
			}
		}
	}
	if row <= 0 {
		return false
	}
	for _, col := range interpreter {
		v := rt.GetColumnAssignment(col)
		rows := slices.Clone(v.Plain.AsBase())
		edit(rows, row)
		rt.OverrideColumn(col, &wiop.ConcreteVector{Plain: field.VecFromBase(rows), Padding: v.Padding})
	}
	return true
}

// mailboxPermutation returns the permutation between the mailbox of the
// interpreter and the rows calling or running it. The mailbox is its A side.
// The message bus reads the mailbox, so a tampered interpreter row reaches the
// bus through this permutation.
func mailboxPermutation(t *testing.T, c *Core) *wiop.TableRelationQuery {
	t.Helper()
	var perms []*wiop.TableRelationQuery
	for _, q := range c.sys.TableRelations {
		if q.Kind == wiop.KindPermutation {
			perms = append(perms, q)
		}
	}
	require.Len(t, perms, 1, "the interpreter mailbox should be the only permutation")
	require.Len(t, perms[0].A, 1, "the mailbox should be the A side of its permutation")
	return perms[0]
}

// redeliverMailbox rewrites the mailbox as zkc fills it: one row per active
// row of the B side of perm. A trace tampered on the B side then still
// satisfies perm, and its mailbox carries the tampered messages to the bus.
func redeliverMailbox(t *testing.T, rt *wiop.Runtime, perm *wiop.TableRelationQuery) {
	t.Helper()
	at := func(tab wiop.Table, e wiop.TableEntry, row int) field.Element {
		if c, ok := wiop.EntryConst(e); ok {
			return c
		}
		view, _ := wiop.EntryView(e)
		require.Zero(t, view.ShiftingOffset, "the mailbox permutation should read unshifted columns")
		m := tab.Module()
		return rt.GetColumnAssignment(view.Column).ElementAtN(m.Padding, m.RuntimeSize(rt), row).AsBase()
	}

	var messages [][]field.Element
	for _, tab := range perm.B {
		for row := range tab.Module().RuntimeSize(rt) {
			if sel := at(tab, tab.Selector, row); sel.IsZero() {
				continue
			}
			message := make([]field.Element, len(tab.Columns))
			for i, e := range tab.Columns {
				message[i] = at(tab, e, row)
			}
			messages = append(messages, message)
		}
	}

	var (
		mailbox = perm.A[0]
		size    = mailbox.Module().RuntimeSize(rt)
		active  = make([]field.Element, size)
	)
	require.LessOrEqual(t, len(messages), size, "the mailbox should have a row for every message")
	for i, e := range mailbox.Columns {
		view, _ := wiop.EntryView(e)
		rows := make([]field.Element, size)
		for k, message := range messages {
			rows[k] = message[i]
		}
		rt.OverrideColumn(view.Column, &wiop.ConcreteVector{Plain: field.VecFromBase(rows)})
	}
	for k := range messages {
		active[k].SetOne()
	}
	rt.OverrideColumn(mailbox.Selector.Column, &wiop.ConcreteVector{Plain: field.VecFromBase(active)})
}

// tamperAction runs f, if set, on the trace round after the trace is assigned.
type tamperAction struct{ f func(*wiop.Runtime) }

func (a *tamperAction) Run(rt *wiop.Runtime) {
	if a.f != nil {
		a.f(rt)
	}
}

// tamperAfterTrace registers a tamperAction right after the action that
// assigns the trace, so that the compiled checks see the tampered trace, as
// they would a wrong one.
func tamperAfterTrace(t *testing.T, c *Core) *tamperAction {
	t.Helper()
	round := c.sys.Rounds[1]
	require.Contains(t, fmt.Sprintf("%T", round.ProverActions[0]), "assignTraceRoundAction",
		"the first action of the trace round should assign the trace")
	tamper := &tamperAction{}
	round.ProverActions = slices.Insert(round.ProverActions, 1, wiop.ProverAction(tamper))
	return tamper
}

// TestCheckAssignment checks that dev-partial rejects a trace that breaks a
// constraint, and one that keeps every row constraint but unbalances the
// message bus.
func TestCheckAssignment(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	// Unsharded so the single shard runs both row constraints and the in-shard
	// message-bus check (sharded runs check the bus across shards via MockMerger).
	c, err := New(Config{
		Mode:      ProverModeDevPartial,
		GuestsDir: dir,
		Profile:   profile.DevPartial().WithoutSharding(),
	})

	require.NoError(t, err)
	tamper := tamperAfterTrace(t, c)

	g, err := c.loadGuest(id)
	require.NoError(t, err)
	inputs, err := c.encodeGuestInputs(Job{}, g)
	require.NoError(t, err)
	lazyTrace, err := c.driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err)
	shard, err := traceShard(lazyTrace, 0)
	require.NoError(t, err)
	assign := func(rt *wiop.Runtime) { c.driver.AssignTraceShard(rt, shard, field.Octuplet{}) }

	interpreter := interpreterColumns(t, c)
	set := func(rt *wiop.Runtime, edit func(rows []field.Element, row int)) {
		require.True(t, setInterpreterRows(rt, interpreter, edit), "two interpreter rows should differ")
	}

	t.Run("honest trace", func(t *testing.T) {
		tamper.f = nil
		_, _, err := c.checkAssignment(assign)
		require.NoError(t, err)
	})

	t.Run("broken constraint", func(t *testing.T) {
		// An inverse column is in a row constraint only, no lookup or bus.
		inv := interpreterColumn(t, c, "(inv ")
		tamper.f = func(rt *wiop.Runtime) {
			require.True(t, setInterpreterRows(rt, []*wiop.Column{inv}, func(rows []field.Element, row int) {
				one := field.One()
				rows[row].Add(&rows[row], &one)
			}), "two interpreter rows should differ")
		}
		_, _, err := c.checkAssignment(assign)
		assert.ErrorContains(t, err, "global quotient check failed")
	})

	t.Run("unbalanced message bus", func(t *testing.T) {
		// A copied row keeps every row constraint, and the mailbox delivers
		// its messages to the bus a second time.
		mailbox := mailboxPermutation(t, c)
		tamper.f = func(rt *wiop.Runtime) {
			set(rt, func(rows []field.Element, row int) { rows[row] = rows[row-1] })
			redeliverMailbox(t, rt, mailbox)
		}
		_, _, err := c.checkAssignment(assign)
		assert.ErrorContains(t, err, "product is")
	})
}

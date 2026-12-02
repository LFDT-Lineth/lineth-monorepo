package zkcdriver

import (
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/zkc/pkg/ir/air"
	"github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

// Compile-time check: unsafe cast between koalabear.Element and field.Element
// assumes identical layout ([1]uint32).
var _ [1]uint32 = koalabear.Element{}
var _ [1]uint32 = field.Element{}

// AssignFromTraceShard assigns the [ProgramRound] columns of the trace to the
// given runtime, and stores the shard in the runtime so that the
// [assignTraceRoundAction] assigns the columns of [Settings.TraceRound] when
// the runtime reaches that round.
func AssignFromTraceShard(
	run *wiop.Runtime,
	shard Shard,
	schema air.Schema[koalabear.Element],
	sharedRandomness field.Octuplet,
) {

	// Only when the system was compiled to expect a γ. The driver does not choose
	// the compiler options, so it cannot assume the caller asked for shared
	// randomness — an unsharded protocol, or one whose compilation was skipped
	// entirely, declares no γ cell to write to.
	if messagebus.HasSharedRandomness(run.System) {
		messagebus.AssignSharedRandomnessSeed(run, sharedRandomness)
	}

	AssignProgramRound(run, shard, schema)

	// The rest of the trace, if any, is assigned by [assignTraceRoundAction]
	// once the runtime reaches [Settings.TraceRound]. The shard is kept in the
	// runtime, which is proper to each proof, and not in the action, which is
	// shared by all the proofs over the system.
	run.SetState(traceShardStateKey, shard)
}

// AssignProgramRound assigns the [ProgramRound] columns from the shard, whose
// other modules may be empty (see [ZkCDriver.TraceProgram]). It is all the
// assignment the commitment to [ProgramRound] needs, in a proof or without one.
func AssignProgramRound(run *wiop.Runtime, shard Shard, schema air.Schema[koalabear.Element]) {
	assignShardRound(run, shard, schema, run.System.Rounds[ProgramRound])
}

// traceShardStateKey is the [wiop.Runtime] state key under which
// [AssignFromTraceShard] stores the shard for [assignTraceRoundAction].
const traceShardStateKey = "zkcdriver-trace-shard"

// assignTraceRoundAction assigns the columns of [Settings.TraceRound] from the
// shard stored in the runtime by [AssignFromTraceShard]. It is registered once
// by [Define] and only holds what is fixed for the system.
type assignTraceRoundAction struct {
	Schema air.Schema[koalabear.Element]
	Round  int
}

// Run implements [wiop.ProverAction].
func (a *assignTraceRoundAction) Run(run *wiop.Runtime) {
	shard, ok := run.GetState(traceShardStateKey)
	if !ok {
		logrus.Panicf("zkcdriver: assignTraceRoundAction: no trace shard in the runtime, AssignFromTraceShard was not called")
	}
	assignShardRound(run, shard.(Shard), a.Schema, run.System.Rounds[a.Round])
	// All the shard columns are now assigned; drop it so that it can be garbage
	// collected for the rest of the proof.
	run.SetState(traceShardStateKey, nil)
}

// assignShardRound assigns the columns of the shard that belong to the given
// round, skipping all the others.
func assignShardRound(
	run *wiop.Runtime,
	shard Shard,
	schema air.Schema[koalabear.Element],
	round *wiop.Round,
) {

	eg := &errgroup.Group{}

	// Parallelize across modules
	for modID := range shard.Width() {
		eg.Go(func() error {

			trMod := shard.Module(modID)
			scMod := schema.Module(modID)

			if scMod.IsStatic() {
				// @alex: the current version of corset flags modules as being
				// static or not static. But it may be the case, that a module
				// has static size, some its column have static content but some
				// do not have static content.
				return nil
			}

			// Iterate each column in module
			parallel.Execute(int(trMod.Width()), func(start, stop int) {
				for id := start; id < stop; id++ {

					var (
						sys         = run.System
						columnIDMap = sys.Annotations[corsetColumnMapAnnotationKey].(map[string]wiop.ObjectID)
						moduleName  = trMod.Name()
						name        = qualifiedCorsetName(moduleName, trMod.Descriptor().Columns[id].Name)
					)

					if _, ok := columnIDMap[name]; !ok {
						logrus.Debugf("zkcdriver: AssignFromTrace: skipping unknown column %q", name)
						continue
					}
					wCol := sys.LookupColumn(columnIDMap[name])
					if wCol.Round() != round {
						continue
					}
					// Read after the round check: a shard of the program
					// modules alone has no data for the others.
					col := trMod.Column(uint(id))

					// Use unsafe cast to avoid per-element Bytes()/SetBytes()
					// round-trip.
					plain := make([]field.Element, col.Len())
					for i := range plain {
						v := col.Get(uint(i))
						plain[i] = *(*field.Element)(unsafe.Pointer(&v))
					}

					// Done
					run.AssignColumn(
						wCol,
						&wiop.ConcreteVector{
							Plain: field.VecFromBase(plain),
						},
					)
				}
			})
			return nil
		})
	}

	if err := eg.Wait(); err != nil {
		logrus.Panicf("zkcdriver: AssignFromTrace failed: %v", err)
	}
}

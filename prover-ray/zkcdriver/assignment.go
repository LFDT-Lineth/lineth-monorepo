package zkcdriver

import (
	"sync"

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

	assignShardRound(run, shard, schema, run.System.Rounds[ProgramRound])

	// The rest of the trace, if any, is assigned by [assignTraceRoundAction]
	// once the runtime reaches [Settings.TraceRound]. The shard is kept in the
	// runtime, which is proper to each proof, and not in the action, which is
	// shared by all the proofs over the system.
	run.SetState(traceShardStateKey, shard)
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
	round := run.System.Rounds[a.Round]
	switch s := shard.(type) {
	case Shard:
		assignShardRound(run, s, a.Schema, round)
	case *PreparedShard:
		s.assignRound(run, round)
	default:
		logrus.Panicf("zkcdriver: assignTraceRoundAction: unexpected trace shard of type %T", shard)
	}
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
	forEachShardColumn(run.System, shard, schema, round, run.AssignColumn)
}

// PreparedShard holds the columns of a shard already copied into prover
// vectors, by round, so that a prove only hands them to its runtime (see
// [ZkCDriver.PrepareShard]). It is used by one prove only: the prover may keep
// or modify what it is assigned.
type PreparedShard struct {
	cols map[*wiop.Round][]preparedColumn
	// The device copies of the columns of each round, uploaded ahead of the
	// prove under the GPU prover (see [wiop.DevicePreload]), stashed for the
	// round's commit once assigned.
	stash, release map[*wiop.Round]func()
}

type preparedColumn struct {
	col *wiop.Column
	v   *wiop.ConcreteVector
}

// prepareShard copies every column of the shard into a prover vector.
func prepareShard(sys *wiop.System, shard Shard, schema air.Schema[koalabear.Element]) *PreparedShard {
	p := &PreparedShard{cols: map[*wiop.Round][]preparedColumn{}}
	var mu sync.Mutex
	forEachShardColumn(sys, shard, schema, nil, func(col *wiop.Column, v *wiop.ConcreteVector) {
		mu.Lock()
		p.cols[col.Round()] = append(p.cols[col.Round()], preparedColumn{col, v})
		mu.Unlock()
	})
	if wiop.DevicePreload != nil {
		p.stash, p.release = map[*wiop.Round]func(){}, map[*wiop.Round]func(){}
		for round, cols := range p.cols {
			var base [][]field.Element
			for _, c := range cols {
				if c.v.Plain.IsBase() {
					base = append(base, c.v.Plain.AsBase())
				}
			}
			p.stash[round], p.release[round] = wiop.DevicePreload(base)
		}
	}
	return p
}

// Release frees the device copies of the rounds a prove did not assign.
func (p *PreparedShard) Release() {
	for round, release := range p.release {
		release()
		delete(p.release, round)
	}
}

// assignRound assigns the prepared columns of the given round, and lets them
// go: the runtime owns them from then on.
func (p *PreparedShard) assignRound(run *wiop.Runtime, round *wiop.Round) {
	for _, c := range p.cols[round] {
		run.AssignColumn(c.col, c.v)
	}
	if stash := p.stash[round]; stash != nil {
		stash()
		delete(p.stash, round)
		delete(p.release, round)
	}
	delete(p.cols, round)
}

// forEachShardColumn copies each column of the shard that belongs to the given
// round (any round if nil) into a prover vector and passes it to emit. It
// copies the modules, and the columns of each, in parallel: emit must be safe
// for concurrent use.
func forEachShardColumn(
	sys *wiop.System,
	shard Shard,
	schema air.Schema[koalabear.Element],
	round *wiop.Round,
	emit func(col *wiop.Column, v *wiop.ConcreteVector),
) {

	eg := &errgroup.Group{}
	columnIDMap := sys.Annotations[corsetColumnMapAnnotationKey].(map[string]wiop.ObjectID)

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
						col        = trMod.Column(uint(id))
						moduleName = trMod.Name()
						name       = qualifiedCorsetName(moduleName, trMod.Descriptor().Columns[id].Name)
					)

					if _, ok := columnIDMap[name]; !ok {
						logrus.Debugf("zkcdriver: AssignFromTrace: skipping unknown column %q", name)
						continue
					}
					wCol := sys.LookupColumn(columnIDMap[name])
					if round != nil && wCol.Round() != round {
						continue
					}

					plain := make([]field.Element, col.Len())
					copyColumn(plain, col)

					emit(wCol, &wiop.ConcreteVector{Plain: field.VecFromBase(plain)})
				}
			})
			return nil
		})
	}

	if err := eg.Wait(); err != nil {
		logrus.Panicf("zkcdriver: copying the shard columns failed: %v", err)
	}
}

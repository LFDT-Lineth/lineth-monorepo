package zkcdriver

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

// TraceProgram returns a shard holding the columns of [programModule] alone,
// traced from the program inputs without executing the guest. The module is
// traced, expanded and padded as in a shard of [ZkCDriver.TryTraceZkcInputs],
// so its columns are those a proof assigns to [ProgramRound]. The other
// modules of the shard are kept, without columns, so that the module indexes
// still match the schema.
//
// inputs are the guest inputs, as for tracing; only the [programModule] entry
// is read. The driver's System must be compiled, as for tracing.
func (a *ZkCDriver) TraceProgram(inputs map[string]bit.Array) (Shard, error) {
	program, ok := inputs[programModule]
	if !ok {
		return Shard{}, fmt.Errorf("zkcdriver: TraceProgram: no %q input", programModule)
	}
	cfg := PadToMinSizes(a.TracingConfig, a.system)
	shard, err := a.BinaryFile.TraceInputs(map[string]bit.Array{programModule: program}, cfg)
	if err != nil {
		return Shard{}, fmt.Errorf("zkcdriver: tracing the %q module: %w", programModule, err)
	}
	return shard, nil
}

// AssignProgramRound assigns the [ProgramRound] columns of shard to run, as
// [AssignFromTraceShard] does, and nothing else.
func (a *ZkCDriver) AssignProgramRound(run *wiop.Runtime, shard Shard) {
	assignShardRound(run, shard, a.BinaryFile.AirConstraints(), run.System.Rounds[ProgramRound])
}

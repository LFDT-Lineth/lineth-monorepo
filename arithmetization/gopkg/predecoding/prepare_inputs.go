package predecoding

import (
	"bytes"
	"maps"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/zkc/pkg/trace"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/LFDT-Lineth/zkc/pkg/util/field"
	"github.com/LFDT-Lineth/zkc/pkg/vm"
)

// PrepareInputs maps and predecodes a guest ELF and adds input data using the
// length-prefixed guest convention. Call [Load], [Predecode] and [EncodeInputs]
// separately for guests expecting raw input or when reusing the same ELF.
func PrepareInputs(
	elfBytes []byte,
	inputData []byte,
	options ...Option,
) (map[string]bit.Array, error) {
	return prepareInputs(elfBytes, inputData, DefaultInputOrigin, options...)
}

// prepareInputs is PrepareInputs with the address where the length-prefixed
// input data is mapped.
func prepareInputs(
	elfBytes []byte,
	inputData []byte,
	inputOrigin uint64,
	options ...Option,
) (map[string]bit.Array, error) {
	cfg, err := applyOptions(options)
	if err != nil {
		return nil, err
	}
	program, err := Load(bytes.NewReader(elfBytes))
	if err != nil {
		return nil, err
	}
	decoded, err := predecode(program, cfg.maxDecodedRecords)
	if err != nil {
		return nil, err
	}
	inputBlobs, err := NewData(
		inputOrigin,
		inputData,
		WithLengthPrefix(),
	)
	if err != nil {
		return nil, err
	}
	inputs, err := encodeInputs(program, inputBlobs, cfg)
	if err != nil {
		return nil, err
	}
	maps.Copy(inputs, decoded.EncodeInputs())
	return inputs, nil
}

//
func TraceVerificationKey[F field.Element[F]](inputs map[string]bit.Array, tracingConfig vm.TraceConfig) (trace.Shard[F], error) {
	bin, err := embedded.CompiledBinaryFile()
	if err != nil {
		return nil, err
	}
	return bin.TraceInputs(inputs, tracingConfig)
}

// 
func TraceDecodeModule[F field.Element[F]](elfBytes []byte, tracingConfig vm.TraceConfig, decodeOptions ...Option) (trace.Shard[F], error) {
	program, err := Load(bytes.NewReader(elfBytes))
	if err != nil {
		return nil, err
	}
	decoded, err := Predecode(program, decodeOptions...)
	if err != nil {
		return nil, err
	}
	inputs := map[string]bit.Array{"decoded": decoded}
	return TraceVerificationKey(inputs, tracingConfig)
}

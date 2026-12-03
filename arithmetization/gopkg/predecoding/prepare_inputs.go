package predecoding

import (
	"bytes"
	"maps"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/zkc/pkg/trace"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/LFDT-Lineth/zkc/pkg/util/field"
	"github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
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

// TraceR5InterpreterInputs traces the given interpreter inputs through the compiled
// R5 binary without executing the program. The returned shard holds those input
// memories, padded and expanded as they would be in a full execution trace.
// - inputs is a map of input names to bit arrays
// For the R5 interpreter, input names can be a subset of the inputs listed
// in arithmetization/src/main/common/inputs.zkc file
// - "decoded": the decoded instruction table
// - "entry_point_and_blobs_count"
// - "blobs_offset_and_size"
// - "blob_data"
// - "instruction_base"
// eg: inputs = map[string]bit.Array{"decoded": decoded}
func TraceR5InterpreterInputs[F field.Element[F], W vm.Word[W]](inputs map[string]bit.Array, tracingConfig vm.TraceConfig) (trace.Shard[F], error) {
	bin, err := embedded.CompileBinaryFile[F, W]()
	if err != nil {
		return trace.Shard[F]{}, err
	}
	return bin.TraceInputs(inputs, tracingConfig)
}

// TraceVerificationKeyFor predecodes the ELF and traces only its decoded
// instruction table for field element F and tracing word W. W must be wide
// enough to hold elements of F. The other interpreter inputs are left empty.
func TraceVerificationKeyFor[F field.Element[F], W vm.Word[W]](elfBytes []byte, tracingConfig vm.TraceConfig, decodeOptions ...Option) (trace.Shard[F], error) {
	// Load the ELF file
	program, err := Load(bytes.NewReader(elfBytes))
	if err != nil {
		return trace.Shard[F]{}, err
	}
	// Predecode the ELF file
	decoded, err := Predecode(program, decodeOptions...)
	if err != nil {
		return trace.Shard[F]{}, err
	}
	// Prepare the inputs. EncodeInputs packs the decoded rows into the bit
	// array the interpreter's decoded ROM expects.
	inputs := map[string]bit.Array{
		DecodedInput: decoded.EncodeInputs()[DecodedInput],
	}
	// Trace the inputs through the compiled R5 binary
	return TraceR5InterpreterInputs[F, W](inputs, tracingConfig)
}

// TraceVerificationKey is [TraceVerificationKeyFor]
// instantiated with [koalabear.Element] and [vm.Uint32].
func TraceVerificationKey(elfBytes []byte, tracingConfig vm.TraceConfig, decodeOptions ...Option) (trace.Shard[koalabear.Element], error) {
	return TraceVerificationKeyFor[koalabear.Element, vm.Uint32](elfBytes, tracingConfig, decodeOptions...)
}

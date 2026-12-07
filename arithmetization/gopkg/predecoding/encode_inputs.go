package predecoding

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sort"

	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)


// Note : these input names are tied to the arithmetization/src/main/common/inputs.zkc file
const (
	// EntryPointAndBlobsCountInput is the public input containing the ELF entry
	// point followed by the number of sparse memory blobs.
	EntryPointAndBlobsCountInput = "entry_point_and_blobs_count"
	// BlobsOffsetAndSizeInput is the public input containing each blob's address
	// and size.
	BlobsOffsetAndSizeInput = "blobs_offset_and_size"
	// BlobsExecutableInput marks which sparse blobs contain executable bytes.
	BlobsExecutableInput = "blobs_executable"
	// BlobsDataInput is the concatenation of the sparse blob data.
	BlobsDataInput = "blobs_data"
	// InstructionBaseInput contains the lowest aligned executable address.
	InstructionBaseInput = "instruction_base"
	// DecodedInput contains the densely packed predecoded instruction rows.
	DecodedInput = "decoded"
)

// EncodeInputs encodes a program and additional memory blobs into raw R5
// public-input bytes. The program blobs and the additional blobs are merged
// and stable-sorted by ascending address, and every per-blob input follows
// that order. Non-empty blobs that overlap, and blobs outside the 32-bit
// address space, are errors, so non-empty blobs have strictly increasing
// addresses. It does not mutate either input and returned byte slices do not
// alias blob data. The options are the mapping options which are
// [WithIncludeExecutable] and [WithSectionsWriter].
func EncodeInputs(
	program Program,
	additional []Blob,
	options ...Option,
) (map[string]bit.Array, error) {
	cfg, err := applyInputOptions(options)
	if err != nil {
		return nil, err
	}
	return encodeInputs(program, additional, cfg)
}

// applyInputOptions builds the encoding config from the options. A nil option
// and a failing option are errors.
func applyInputOptions(options []Option) (config, error) {
	cfg := config{}
	for _, option := range options {
		if option == nil {
			return config{}, fmt.Errorf("applying input option: nil option")
		}
		if err := option(&cfg); err != nil {
			return config{}, fmt.Errorf("applying input option: %w", err)
		}
	}
	if cfg.maxDecodedRecordsSet {
		return config{}, fmt.Errorf(
			"applying input option: WithMaxDecodedRecords does not apply to EncodeInputs; pass it to Predecode")
	}
	return cfg, nil
}

func encodeInputs(program Program, additional []Blob, cfg config) (map[string]bit.Array, error) {
	blobs := mergeAndSortBlobs(program.Blobs, additional)
	if err := validateBlobsRanges(blobs); err != nil {
		return nil, err
	}
	if err := writeSectionsIfRequested(cfg.sectionsWriter, blobs); err != nil {
		return nil, err
	}

	entryPoint, addresses, dataSize, err := u32Layout(program.EntryPoint, blobs)
	if err != nil {
		return nil, err
	}

	entryAndCount := encodeEntryAndCount(entryPoint, len(blobs))
	offsetsAndSizes, data := encodeBlobTables(addresses, blobs, dataSize)

	inputs := buildInputs(entryAndCount, offsetsAndSizes, data)
	if cfg.includeExecutable {
		inputs[BlobsExecutableInput] = BitArrayFromBytes(encodeExecutableBits(blobs)...)
	}
	return inputs, nil
}

// encodeEntryAndCount encodes the entry point and the blob count as two
// big-endian u32 values.
func encodeEntryAndCount(entryPoint uint32, count int) []byte {
	entryAndCount := binary.BigEndian.AppendUint32(nil, entryPoint)
	return binary.BigEndian.AppendUint32(entryAndCount, uint32(count))
}

// encodeBlobTables encodes one big-endian address and size per blob, and the
// blob bytes concatenated in the same order.
func encodeBlobTables(addresses []uint32, blobs []Blob, dataSize int) ([]byte, []byte) {
	offsetsAndSizes := make([]byte, 0, 8*len(blobs))
	data := make([]byte, 0, dataSize)
	for i, blob := range blobs {
		offsetsAndSizes = binary.BigEndian.AppendUint32(offsetsAndSizes, addresses[i])
		offsetsAndSizes = binary.BigEndian.AppendUint32(
			offsetsAndSizes,
			uint32(len(blob.Data)),
		)
		data = append(data, blob.Data...)
	}
	return offsetsAndSizes, data
}

// buildInputs wraps the entry header, the blob offsets and sizes, and the blob
// data in bit arrays, keyed by their input names.
func buildInputs(entryAndCount, offsetsAndSizes, data []byte) map[string]bit.Array {
	return map[string]bit.Array{
		EntryPointAndBlobsCountInput: BitArrayFromBytes(entryAndCount...),
		BlobsOffsetAndSizeInput:      BitArrayFromBytes(offsetsAndSizes...),
		BlobsDataInput:               BitArrayFromBytes(data...),
	}
}

// mergeAndSortBlobs returns a new slice with the blobs of first followed by the
// blobs of second, ordered by ascending address. The sort is stable, so blobs
// with the same address keep their order. Neither input is modified.
func mergeAndSortBlobs(first, second []Blob) []Blob {
	blobs := make([]Blob, 0, len(first)+len(second))
	blobs = append(blobs, first...)
	blobs = append(blobs, second...)
	sort.SliceStable(blobs, func(i, j int) bool {
		return blobs[i].Address < blobs[j].Address
	})
	return blobs
}

// writeSectionsIfRequested writes the sections table when a writer is set. A
// nil writer writes nothing.
func writeSectionsIfRequested(writer io.Writer, blobs []Blob) error {
	if writer == nil {
		return nil
	}
	if err := writeSections(writer, blobs); err != nil {
		return fmt.Errorf("writing sections: %w", err)
	}
	return nil
}

func writeSections(writer io.Writer, blobs []Blob) error {
	if _, err := fmt.Fprintln(
		writer,
		"index, offset,             size,               exec, name",
	); err != nil {
		return err
	}
	for i, blob := range blobs {
		executable := "no"
		if blob.Executable {
			executable = "yes"
		}
		if _, err := fmt.Fprintf(
			writer,
			"%-5d, 0x%016x, 0x%016x, %-3s, %s\n",
			i,
			blob.Address,
			len(blob.Data),
			executable,
			blob.Name,
		); err != nil {
			return err
		}
	}
	return nil
}

// u32Layout returns the entry point, the blob addresses and the total blob data
// size as u32 values, which is what the arithmetization reads. It fails when the
// address space check fails, or when the blob count or the data size does not
// fit in a u32.
func u32Layout(entryPoint uint64, blobs []Blob) (uint32, []uint32, int, error) {
	entry, addresses, err := addressSpace32(entryPoint, blobs)
	if err != nil {
		return 0, nil, 0, err
	}
	// The blob count, blob sizes and blobs_data indexes are u32 in the
	// arithmetization.
	dataSize := blobDataSize(blobs)
	if uint64(len(blobs)) > math.MaxUint32 || uint64(dataSize) > math.MaxUint32 {
		return 0, nil, 0, fmt.Errorf(
			"%d memory blobs with %d bytes exceed the u32 input limit",
			len(blobs),
			dataSize,
		)
	}
	return entry, addresses, dataSize, nil
}

// addressSpace32 returns the entry point and blob addresses as u32. It rejects
// an entry point or blob address above the 32-bit guest address space of the
// arithmetization, and a non-empty blob that runs past it.
func addressSpace32(entryPoint uint64, blobs []Blob) (uint32, []uint32, error) {
	if entryPoint > math.MaxUint32 {
		return 0, nil, fmt.Errorf("entry point %#x is outside the 32-bit address space", entryPoint)
	}
	addresses := make([]uint32, len(blobs))
	for i, blob := range blobs {
		if blob.Address > math.MaxUint32 || uint64(len(blob.Data)) > math.MaxUint32+1-blob.Address {
			return 0, nil, fmt.Errorf(
				"memory blob at %#x with %d bytes is outside the 32-bit address space",
				blob.Address,
				len(blob.Data),
			)
		}
		addresses[i] = uint32(blob.Address)
	}
	return uint32(entryPoint), addresses, nil
}

func blobDataSize(blobs []Blob) int {
	var size int
	for _, blob := range blobs {
		size += len(blob.Data)
	}
	return size
}

func encodeExecutableBits(blobs []Blob) []byte {
	bits := make([]byte, (len(blobs)+7)/8)
	for i, blob := range blobs {
		if blob.Executable {
			bits[i/8] |= 1 << (7 - uint(i%8))
		}
	}
	return bits
}

// validateBlobsRanges checks blobs that are sorted by ascending address. It
// rejects a non-empty blob whose end overflows the address space, or that
// starts before the end of the previous non-empty blob. Empty blobs are
// ignored.
func validateBlobsRanges(blobs []Blob) error {
	var previousAddress, previousEnd uint64
	hasPrevious := false
	for _, blob := range blobs {
		if len(blob.Data) == 0 {
			continue
		}
		end := blob.Address + uint64(len(blob.Data))
		if end < blob.Address {
			return fmt.Errorf(
				"memory blob at %#x with %d bytes overflows address space",
				blob.Address,
				len(blob.Data),
			)
		}
		if hasPrevious && blob.Address < previousEnd {
			return fmt.Errorf(
				"memory blob at %#x overlaps blob at %#x ending at %#x",
				blob.Address,
				previousAddress,
				previousEnd,
			)
		}
		previousAddress, previousEnd, hasPrevious = blob.Address, end, true
	}
	return nil
}

// EncodeInputs returns fresh raw input bytes suitable for ZkC input loading.
func (program DecodedProgram) EncodeInputs() map[string]bit.Array {
	return map[string]bit.Array{
		InstructionBaseInput: encodeInstructionBase(program.InstructionBase),
		DecodedInput:         encodeDecodedRows(program.Decoded),
	}
}

// encodeInstructionBase encodes the instruction base as a big-endian u32.
func encodeInstructionBase(base uint64) bit.Array {
	return BitArrayFromBytes(binary.BigEndian.AppendUint32(nil, uint32(base))...)
}

// encodeDecodedRows copies the decoded rows into a bit array. Each row is a
// fixed number of bits, so the padding bits of the final byte are discarded.
func encodeDecodedRows(decoded []byte) bit.Array {
	rows := append([]byte(nil), decoded...)
	nbits := ((uint(len(rows)) * 8) / BitsPerRowOfModuleDecoded) * BitsPerRowOfModuleDecoded
	return bit.NewArray(rows, nbits, bit.BigEndian)
}

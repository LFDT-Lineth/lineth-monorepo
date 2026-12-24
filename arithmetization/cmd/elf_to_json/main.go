package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

type inputBytes struct {
	data    []byte
	options []predecoding.DataOption
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, output, errorOutput io.Writer) error {
	flags := flag.NewFlagSet("elf_to_json", flag.ContinueOnError)
	flags.SetOutput(errorOutput)
	help := flags.Bool("help", false, "show command usage")
	shortHelp := flags.Bool("h", false, "show command usage")
	flags.Usage = func() {
		_, _ = fmt.Fprint(errorOutput, `Convert a RISC-V ELF and guest input into R5 ZkC JSON inputs.

Usage:
  elf_to_json [options] <elf-file> <input> [input-offset]

Arguments:
  elf-file     Statically linked RISC-V ELF executable
  input        Raw text, 0x hex, @file.hex, @file.ssz, or @file.bin
  input-offset Guest memory address, in decimal or 0x notation
               (default: 0x08800000)

Options:
`)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *help || *shortHelp {
		flags.Usage()
		return nil
	}
	if flags.NArg() < 2 || flags.NArg() > 3 {
		flags.Usage()
		return fmt.Errorf("expected 2 or 3 positional arguments, got %d", flags.NArg())
	}
	args = flags.Args()
	elfBytes, err := os.ReadFile(args[0])
	if err != nil {
		return fmt.Errorf("error opening ELF file: %w", err)
	}
	program, err := predecoding.Load(bytes.NewReader(elfBytes))
	if err != nil {
		return err
	}
	input, err := parseInput(args[1])
	if err != nil {
		return fmt.Errorf("error: %w", err)
	}
	inputOffset, err := parseInputOffset(args)
	if err != nil {
		return fmt.Errorf("error reading input bytes offset: %w", err)
	}

	additional, err := inputBlobs(inputOffset, input)
	if err != nil {
		return err
	}
	// main.zkc copies blobs into RAM as u32 words: pad the last program blob and
	// the last input blob, and require every other blob to be word-sized already.
	program.Blobs = padLastBlob(program.Blobs)
	additional = padLastBlob(additional)
	if err := checkWordSizedBlobs(program.Blobs, additional); err != nil {
		return err
	}
	decodeOptions, err := decodeOptionsFromEnv()
	if err != nil {
		return err
	}
	decoded, err := predecoding.Predecode(program, decodeOptions...)
	if err != nil {
		return err
	}

	mappingOptions, sectionsFile, err := mappingOptionsFromEnv(args[0])
	if err != nil {
		return err
	}
	if sectionsFile != nil {
		defer func() {
			if sectionsFile != nil {
				_ = sectionsFile.Close()
			}
		}()
	}
	inputs, err := predecoding.EncodeInputs(program, additional, mappingOptions...)
	if err != nil {
		return err
	}
	if sectionsFile != nil {
		if err := sectionsFile.Close(); err != nil {
			return fmt.Errorf("error writing ELF sections file: %w", err)
		}
		sectionsFile = nil
	}
	for name, data := range decoded.EncodeInputs() {
		inputs[name] = data
	}
	return writeJSON(output, inputs)
}

func parseInput(argument string) (inputBytes, error) {
	if path, isFile := strings.CutPrefix(argument, "@"); isFile {
		extension := filepath.Ext(path)
		if extension != ".hex" && extension != ".ssz" && extension != ".bin" {
			return inputBytes{}, fmt.Errorf("unsupported input file %q: expected .hex, .ssz, or .bin suffix", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return inputBytes{}, fmt.Errorf("reading input file %q: %w", path, err)
		}
		switch extension {
		case ".hex":
			fields := strings.Fields(string(data))
			if len(fields) != 1 {
				return inputBytes{}, fmt.Errorf("hex input file %q must contain one 0x-prefixed value, got %d fields", path, len(fields))
			}
			decoded, err := parseHexInput(fields[0])
			return inputBytes{data: decoded}, err
		case ".ssz":
			return inputBytes{
				data: data,
				options: []predecoding.DataOption{
					predecoding.WithName("ssz"),
					predecoding.WithLengthPrefix(),
				},
			}, nil
		case ".bin":
			return inputBytes{data: data}, nil
		}
	}
	if strings.HasPrefix(argument, "0x") || strings.HasPrefix(argument, "0X") {
		data, err := parseHexInput(argument)
		return inputBytes{data: data}, err
	}
	return inputBytes{data: []byte(argument)}, nil
}

func parseHexInput(argument string) ([]byte, error) {
	if !strings.HasPrefix(argument, "0x") && !strings.HasPrefix(argument, "0X") {
		return nil, fmt.Errorf("expected 0x-prefixed input bytes, got %q", argument)
	}
	data, err := hex.DecodeString(argument[2:])
	if err != nil {
		return nil, fmt.Errorf("decoding hex input bytes: %w", err)
	}
	slices.Reverse(data)
	return data, nil
}

func inputBlobs(offset uint64, input inputBytes) ([]predecoding.Blob, error) {
	return predecoding.NewData(offset, input.data, input.options...)
}

// wordSize is the size in bytes of the u32 words that main.zkc copies from
// blobs_data into RAM.
const wordSize = 4

// Padding bytes. noopBytes is the RISC-V NOP addi x0, x0, 0 (0x00000013) in
// memory order.
var (
	noopBytes = [wordSize]byte{0x13, 0x00, 0x00, 0x00}
	zeroBytes = [wordSize]byte{}
)

// padLastBlob returns blobs with the blob at the highest address padded to a
// multiple of wordSize bytes: with NOP bytes when the blob is executable, and
// with zeros otherwise, since the bytes after a data section may belong to a
// zero-initialized .bss that is not loaded. Addresses are unchanged, so only
// bytes after the end of that blob are added. blobs is not modified.
func padLastBlob(blobs []predecoding.Blob) []predecoding.Blob {
	if len(blobs) == 0 {
		return blobs
	}
	last := 0
	for i, blob := range blobs {
		if blob.Address >= blobs[last].Address {
			last = i
		}
	}
	missing := (wordSize - len(blobs[last].Data)%wordSize) % wordSize
	if missing == 0 {
		return blobs
	}
	filler := zeroBytes
	if blobs[last].Executable {
		filler = noopBytes
	}
	padded := slices.Clone(blobs)
	padded[last].Data = slices.Concat(blobs[last].Data, filler[:missing])
	return padded
}

// checkWordSizedBlobs rejects any blob whose size is not a multiple of
// wordSize. main.zkc copies each blob into RAM as blob_size/4 u32 words and
// indexes blobs_data by word, so a shorter blob would drop its trailing bytes
// and shift the words of every following blob.
func checkWordSizedBlobs(groups ...[]predecoding.Blob) error {
	for _, blobs := range groups {
		for _, blob := range blobs {
			if len(blob.Data)%wordSize != 0 {
				return fmt.Errorf(
					"memory blob %q at %#x has %d bytes, not a multiple of %d",
					blob.Name,
					blob.Address,
					len(blob.Data),
					wordSize,
				)
			}
		}
	}
	return nil
}

func parseInputOffset(arguments []string) (uint64, error) {
	if len(arguments) == 2 {
		return predecoding.DefaultInputOrigin, nil
	}
	return strconv.ParseUint(arguments[2], 0, 64)
}

func decodeOptionsFromEnv() ([]predecoding.Option, error) {
	value := os.Getenv("ELF2JSON_MAX_DECODED_RECORDS")
	if value == "" {
		return nil, nil
	}
	maximum, err := strconv.ParseUint(value, 0, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid ELF2JSON_MAX_DECODED_RECORDS %q: %w", value, err)
	}
	return []predecoding.Option{predecoding.WithMaxDecodedRecords(maximum)}, nil
}

func mappingOptionsFromEnv(elfPath string) ([]predecoding.Option, *os.File, error) {
	includeExecutable, err := boolEnv("ELF2JSON_PREDECODING_PROOF")
	if err != nil {
		return nil, nil, err
	}
	writeSections, err := boolEnv("ELF2JSON_WRITE_SECTIONS")
	if err != nil {
		return nil, nil, err
	}
	var options []predecoding.Option
	if includeExecutable {
		options = append(options, predecoding.WithIncludeExecutable())
	}
	if !writeSections {
		return options, nil, nil
	}
	file, err := os.Create(strings.TrimSuffix(elfPath, ".elf") + ".sections")
	if err != nil {
		return nil, nil, fmt.Errorf("error creating ELF sections file: %w", err)
	}
	return append(options, predecoding.WithSectionsWriter(file)), file, nil
}

func boolEnv(name string) (bool, error) {
	switch value := os.Getenv(name); value {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false, got %q", name, value)
	}
}

func writeJSON(output io.Writer, inputs map[string]bit.Array) error {
	var (
		entry              = inputs[predecoding.EntryPointAndBlobsCountInput]
		metadata           = inputs[predecoding.BlobsOffsetAndSizeInput]
		data               = inputs[predecoding.BlobsDataInput]
		predecBaseInput    = inputs[predecoding.InstructionBaseInput]
		predecDecodedInput = inputs[predecoding.DecodedInput]
		//
		entryBytes           = entry.Bytes()
		metadataBytes        = metadata.Bytes()
		dataBytes            = data.Bytes()
		predecBaseInputBytes = predecBaseInput.Bytes()
	)
	if len(entryBytes) != 8 || len(metadataBytes)%8 != 0 {
		return fmt.Errorf("invalid encoded ELF input lengths")
	}
	metadataRecords := splitHexRecords(metadataBytes, 8, "_")
	dataRecords, err := splitBlobData(dataBytes, metadataBytes)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(output, "{"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "\t%q: \"0x%s_%s\",\n", predecoding.EntryPointAndBlobsCountInput, hex.EncodeToString(entryBytes[:4]), hex.EncodeToString(entryBytes[4:])); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "\t%q: \"0x%s\",\n", predecoding.BlobsOffsetAndSizeInput, strings.Join(metadataRecords, "____")); err != nil {
		return err
	}
	if executable, ok := inputs[predecoding.BlobsExecutableInput]; ok {
		if _, err := fmt.Fprintf(output, "\t%q: \"0x%s\",\n", predecoding.BlobsExecutableInput, hex.EncodeToString(executable.Bytes())); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(output, "\t%q: \"0x%s\",\n", predecoding.BlobsDataInput, strings.Join(dataRecords, "____")); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "\t%q: \"0x%s\",\n", predecoding.InstructionBaseInput, hex.EncodeToString(predecBaseInputBytes)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "\t%q: \"0x%s\"\n", predecoding.DecodedInput, predecDecodedInput.String()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, "}")
	return err
}

func splitHexRecords(data []byte, size int, fieldSeparator string) []string {
	records := make([]string, 0, len(data)/size)
	for len(data) != 0 {
		record := data[:size]
		if fieldSeparator == "_" {
			records = append(records, hex.EncodeToString(record[:4])+"_"+hex.EncodeToString(record[4:]))
		} else {
			records = append(records, hex.EncodeToString(record))
		}
		data = data[size:]
	}
	return records
}

func splitBlobData(data, metadata []byte) ([]string, error) {
	var records []string
	for len(metadata) != 0 {
		size := uint64(binary.BigEndian.Uint32(metadata[4:8]))
		metadata = metadata[8:]
		if size > uint64(len(data)) {
			return nil, fmt.Errorf("blob metadata exceeds encoded data")
		}
		if size%wordSize != 0 {
			return nil, fmt.Errorf("blob size %d is not a multiple of %d", size, wordSize)
		}
		if size != 0 {
			records = append(records, hex.EncodeToString(swapWordBytes(data[:size])))
		}
		data = data[size:]
	}
	if len(data) != 0 {
		return nil, fmt.Errorf("encoded blob data exceeds metadata")
	}
	return records, nil
}

// swapWordBytes returns a copy of data, whose length must be a multiple of
// wordSize, with the bytes of every wordSize-byte word reversed. Blob bytes
// are in memory order, so each word is little-endian; ZkC parses each
// blobs_data element as a big-endian u32, so after the swap the element is
// the word's value and main.zkc can write it to RAM with write_32 as is.
func swapWordBytes(data []byte) []byte {
	swapped := make([]byte, len(data))
	for i := 0; i < len(data); i += wordSize {
		binary.BigEndian.PutUint32(swapped[i:], binary.LittleEndian.Uint32(data[i:]))
	}
	return swapped
}

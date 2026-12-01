package predecoding

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"io"
)

const (
	// DefaultInputOrigin is the _in_start address used by Lineth R5 guests.
	DefaultInputOrigin uint64 = 0x08800000
)

// Blob is a contiguous region mapped into guest memory.
type Blob struct {
	Address uint64
	Data    []byte
	// Name is used only by diagnostic sections output.
	Name       string
	Executable bool
}

// Program is the contribution of an ELF to the R5 inputs. Blob data returned
// by [Load] is owned by Program and remains valid after the reader is closed.
type Program struct {
	EntryPoint uint64
	Blobs      []Blob
}

type dataConfig struct {
	name         string
	lengthPrefix bool
}

// DataOption configures blobs created by [NewData].
type DataOption func(*dataConfig) error

// WithName assigns a descriptive blob name. Length-prefixed data uses the name
// with _length and _payload suffixes. Names are used only by diagnostic
// sections output and do not affect R5 inputs.
func WithName(name string) DataOption {
	return func(cfg *dataConfig) error {
		if name == "" {
			return fmt.Errorf("blob name is empty")
		}
		cfg.name = name
		return nil
	}
}

// WithLengthPrefix stores an eight-byte little-endian data length before the
// payload. Guests that read raw bytes directly must not use this option.
func WithLengthPrefix() DataOption {
	return func(cfg *dataConfig) error {
		cfg.lengthPrefix = true
		return nil
	}
}

// Load parses a guest ELF and copies its allocated, file-backed sections into
// sparse memory blobs. Zero-filled SHT_NOBITS sections are omitted because R5
// memory is initialized to zero.
func Load(r io.ReaderAt) (Program, error) {
	elfFile, err := elf.NewFile(r)
	if err != nil {
		return Program{}, fmt.Errorf("parsing guest ELF: %w", err)
	}

	blobs, err := extractBlobs(elfFile)
	if err != nil {
		return Program{}, err
	}
	return Program{EntryPoint: elfFile.Entry, Blobs: blobs}, nil
}

// loadableSegments returns the PT_LOAD segments with non-zero memory size.
func loadableSegments(elfFile *elf.File) []*elf.Prog {
	var segments []*elf.Prog
	for _, programHeader := range elfFile.Progs {
		if programHeader.Type == elf.PT_LOAD && programHeader.Memsz != 0 {
			segments = append(segments, programHeader)
		}
	}
	return segments
}

// segmentEnd validates a loadable segment and returns the end of its memory
// range. It rejects a file size larger than the memory size, and a memory range
// that overflows the address space.
func segmentEnd(programHeader *elf.Prog) (uint64, error) {
	if programHeader.Filesz > programHeader.Memsz {
		return 0, fmt.Errorf(
			"loadable segment at %#x has file size larger than memory size",
			programHeader.Vaddr,
		)
	}
	end := programHeader.Vaddr + programHeader.Memsz
	if end < programHeader.Vaddr {
		return 0, fmt.Errorf(
			"loadable segment address overflow at %#x",
			programHeader.Vaddr,
		)
	}
	return end, nil
}

// sectionEnd returns the end of the address range of a section. It rejects a
// range that overflows the address space.
func sectionEnd(section *elf.Section) (uint64, error) {
	end := section.Addr + section.Size
	if end < section.Addr {
		return 0, fmt.Errorf(
			"section %s address overflow at %#x",
			section.Name,
			section.Addr,
		)
	}
	return end, nil
}

// isWithin reports whether the range [start, end) lies fully inside the range
// [outerStart, outerEnd). A section outside the current segment is left to the
// segment that contains it.
func isWithin(start, end, outerStart, outerEnd uint64) bool {
	return start >= outerStart && end <= outerEnd
}

// isLoadableSection reports whether a section puts bytes into memory. Empty
// sections are skipped, and so are SHT_NOBITS sections such as .bss (R5 memory
// starts zeroed) and sections without SHF_ALLOC such as debug info and the
// symbol table.
func isLoadableSection(section *elf.Section) bool {
	return section.Size != 0 &&
		section.Type != elf.SHT_NOBITS &&
		section.Flags&elf.SHF_ALLOC != 0
}

// extractBlobs returns one blob per loadable section of each PT_LOAD segment,
// in program-header order and, within a segment, in section-header order.
// An ELF without any loadable section is an error.
func extractBlobs(elfFile *elf.File) ([]Blob, error) {
	var blobs []Blob
	for _, programHeader := range loadableSegments(elfFile) {
		programEnd, err := segmentEnd(programHeader)
		if err != nil {
			return nil, err
		}

		for _, section := range elfFile.Sections {
			if !isLoadableSection(section) {
				continue
			}
			end, err := sectionEnd(section)
			if err != nil {
				return nil, err
			}
			if !isWithin(section.Addr, end, programHeader.Vaddr, programEnd) {
				continue
			}

			data, err := readSection(section)
			if err != nil {
				return nil, err
			}
			blobs = append(blobs, buildBlob(section, data))
		}
	}
	if len(blobs) == 0 {
		return nil, fmt.Errorf("guest ELF has no loadable sections")
	}
	return blobs, nil
}

// readSection copies the bytes of a section out of the ELF. It fails when the
// read fails or returns fewer bytes than the section size.
func readSection(section *elf.Section) ([]byte, error) {
	data, err := io.ReadAll(section.Open())
	if err != nil {
		return nil, fmt.Errorf("reading ELF section %s: %w", section.Name, err)
	}
	if uint64(len(data)) != section.Size {
		return nil, fmt.Errorf(
			"short read for section %s: got %d bytes, expected %d",
			section.Name,
			len(data),
			section.Size,
		)
	}
	return data, nil
}

// buildBlob builds the blob of a section from its virtual address, its bytes
// and its name. The blob is executable when the section has SHF_EXECINSTR.
func buildBlob(section *elf.Section, data []byte) Blob {
	return Blob{
		Address:    section.Addr,
		Data:       data,
		Name:       section.Name,
		Executable: section.Flags&elf.SHF_EXECINSTR != 0,
	}
}

// NewData maps data at the given address. WithLengthPrefix stores an eight-byte
// little-endian length at that address and the payload eight bytes later. The
// R5 interpreter itself does not require this framing. The payload is not
// copied until [EncodeInputs] constructs the final input map.
func NewData(
	address uint64,
	data []byte,
	options ...DataOption,
) ([]Blob, error) {
	cfg, err := applyDataOptions(options)
	if err != nil {
		return nil, err
	}
	if !cfg.lengthPrefix {
		return rawBlobs(address, data, cfg.name), nil
	}
	return lengthPrefixedBlobs(address, data, cfg.name)
}

// applyDataOptions builds the data config from the options. A nil option and a
// failing option are errors.
func applyDataOptions(options []DataOption) (dataConfig, error) {
	cfg := dataConfig{}
	for _, option := range options {
		if option == nil {
			return dataConfig{}, fmt.Errorf("applying data option: nil option")
		}
		if err := option(&cfg); err != nil {
			return dataConfig{}, fmt.Errorf("applying data option: %w", err)
		}
	}
	return cfg, nil
}

// rawBlobs maps data as one blob at address, or no blob when data is empty.
func rawBlobs(address uint64, data []byte, name string) []Blob {
	if len(data) == 0 {
		return nil
	}
	return []Blob{{Address: address, Data: data, Name: name}}
}

// lengthPrefixedBlobs maps an eight-byte little-endian length at address and
// the payload eight bytes later. An empty payload gives only the length blob.
// A name gets the suffixes _length and _payload. It rejects an address whose
// payload address overflows.
func lengthPrefixedBlobs(address uint64, data []byte, name string) ([]Blob, error) {
	payloadAddr, err := payloadAddress(address)
	if err != nil {
		return nil, err
	}

	blobs := []Blob{newBlob(address, lengthPrefix(len(data)), name, "_length")}
	if len(data) != 0 {
		blobs = append(blobs, newBlob(payloadAddr, data, name, "_payload"))
	}
	return blobs, nil
}

// newBlob builds a non-executable blob at address, named after name and suffix.
// The blob stays unnamed when name is empty.
func newBlob(address uint64, data []byte, name, suffix string) Blob {
	return Blob{Address: address, Data: data, Name: suffixedName(name, suffix)}
}

// lengthPrefixSize is the size in bytes of the length prefix.
const lengthPrefixSize = 8

// payloadAddress returns the address of the payload, eight bytes after the
// length prefix at address. It fails when that address overflows.
func payloadAddress(address uint64) (uint64, error) {
	payloadAddr := address + lengthPrefixSize
	if payloadAddr < address {
		return 0, fmt.Errorf("data input offset overflow: in_origin=%#x", address)
	}
	return payloadAddr, nil
}

// lengthPrefix encodes a payload length as an eight-byte little-endian prefix.
func lengthPrefix(length int) []byte {
	prefix := make([]byte, lengthPrefixSize)
	binary.LittleEndian.PutUint64(prefix, uint64(length))
	return prefix
}

// suffixedName appends suffix to name, and keeps an empty name empty.
func suffixedName(name, suffix string) string {
	if name == "" {
		return ""
	}
	return name + suffix
}

package predecoding

import (
	"bytes"
	"errors"
	"io"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

// ------------------------------------------------------------
// encodeInputs
// ------------------------------------------------------------

// TestMergeAndSortBlobs checks that the blobs of both inputs are returned in
// ascending address order, that blobs with the same address keep the order of
// the inputs, and that the inputs are not modified.
func TestMergeAndSortBlobs(t *testing.T) {
	tests := []struct {
		name   string
		first  []Blob
		second []Blob
		want   []string
	}{
		{name: "both empty"},
		{name: "first only", first: []Blob{{Address: 0x1000, Name: "a"}}, want: []string{"a"}},
		{name: "second only", second: []Blob{{Address: 0x1000, Name: "b"}}, want: []string{"b"}},
		{name: "sorted across inputs", first: []Blob{{Address: 0x3000, Name: "a"}},
			second: []Blob{{Address: 0x1000, Name: "b"}}, want: []string{"b", "a"}},
		{name: "same address keeps first before second", first: []Blob{{Address: 0x1000, Name: "a"}},
			second: []Blob{{Address: 0x1000, Name: "b"}}, want: []string{"a", "b"}},
	}
	for _, tt := range tests {
		first := slices.Clone(tt.first)
		second := slices.Clone(tt.second)
		got := mergeAndSortBlobs(tt.first, tt.second)
		var names []string
		for _, blob := range got {
			names = append(names, blob.Name)
		}
		if !slices.Equal(names, tt.want) {
			t.Fatalf("%s: names = %v, want %v", tt.name, names, tt.want)
		}
		if !reflect.DeepEqual(tt.first, first) || !reflect.DeepEqual(tt.second, second) {
			t.Fatalf("%s: an input was modified", tt.name)
		}
	}
}

// TestValidateBlobsRanges checks blobs sorted by address. Touching blobs and gaps
// are accepted. Empty blobs are ignored. A blob whose end wraps the address
// space, and a blob that starts before the end of the previous non-empty blob,
// are rejected.
func TestValidateBlobsRanges(t *testing.T) {
	blob := func(address uint64, size int) Blob {
		return Blob{Address: address, Data: make([]byte, size)}
	}
	tests := []struct {
		name    string
		blobs   []Blob
		wantErr string
	}{
		{name: "no blobs"},
		{name: "one blob", blobs: []Blob{blob(0x1000, 4)}},
		{name: "touching blobs", blobs: []Blob{blob(0x1000, 4), blob(0x1004, 4)}},
		{name: "gap between blobs", blobs: []Blob{blob(0x1000, 4), blob(0x2000, 4)}},
		{name: "empty blob inside another", blobs: []Blob{blob(0x1000, 8), blob(0x1004, 0)}},
		{name: "empty blob at the top", blobs: []Blob{blob(^uint64(0), 0)}},
		{name: "ends at the top", blobs: []Blob{blob(^uint64(0)-4, 4)}},
		{name: "end wraps", blobs: []Blob{blob(^uint64(0)-3, 4)}, wantErr: "overflows address space"},
		{name: "overlap", blobs: []Blob{blob(0x1000, 8), blob(0x1004, 4)},
			wantErr: "memory blob at 0x1004 overlaps blob at 0x1000 ending at 0x1008"},
		{name: "same address", blobs: []Blob{blob(0x1000, 4), blob(0x1000, 4)},
			wantErr: "memory blob at 0x1000 overlaps blob at 0x1000 ending at 0x1004"},
		{name: "empty blob does not move the previous end", blobs: []Blob{
			blob(0x1000, 8), blob(0x1004, 0), blob(0x1006, 4),
		}, wantErr: "memory blob at 0x1006 overlaps blob at 0x1000 ending at 0x1008"},
	}
	for _, tt := range tests {
		err := validateBlobsRanges(tt.blobs)
		expectErr(t, tt.name, err, tt.wantErr)
	}
}

var errWrite = errors.New("write failed")

// errWriter is an io.Writer whose every write fails with errWrite.
type errWriter struct{}

func (errWriter) Write([]byte) (int, error) {
	return 0, errWrite
}

// failAfterWriter is an io.Writer that accepts remaining writes, then fails
// every write with errWrite.
type failAfterWriter struct {
	remaining int
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, errWrite
	}
	w.remaining--
	return len(p), nil
}

// TestWriteSectionsIfRequested checks that the sections table is written only
// when a writer is set, and that a failing write is returned wrapped. The table
// is compared in full: the header, then one row per blob with its index,
// address, size, executable flag and name. An unnamed blob has an empty name.
func TestWriteSectionsIfRequested(t *testing.T) {
	const table = "index, offset,             size,               exec, name\n" +
		"0    , 0x0000000000001000, 0x0000000000000004, yes, .text\n" +
		"1    , 0x0000000000002000, 0x0000000000000004, no , .data\n" +
		"2    , 0x0000000000003000, 0x0000000000000002, no , \n"
	tests := []struct {
		name      string
		newWriter func(buf *bytes.Buffer) io.Writer
		wantTable string
		wantErr   bool
	}{
		{name: "nil writer writes nothing", newWriter: func(*bytes.Buffer) io.Writer {
			return nil
		}},
		{name: "writer receives the table", newWriter: func(buf *bytes.Buffer) io.Writer {
			return buf
		}, wantTable: table},
		{name: "header write error is returned", newWriter: func(*bytes.Buffer) io.Writer {
			return errWriter{}
		}, wantErr: true},
		// The header is the first write, so one accepted write fails on the row.
		{name: "row write error is returned", newWriter: func(*bytes.Buffer) io.Writer {
			return &failAfterWriter{remaining: 1}
		}, wantErr: true},
	}
	blobs := []Blob{
		{Address: 0x1000, Data: testText, Name: ".text", Executable: true},
		{Address: 0x2000, Data: testText, Name: ".data"},
		{Address: 0x3000, Data: []byte{1, 2}},
	}
	for _, tt := range tests {
		var buf bytes.Buffer
		err := writeSectionsIfRequested(tt.newWriter(&buf), blobs)
		if (err != nil) != tt.wantErr {
			t.Fatalf("%s: err = %v, wantErr = %v", tt.name, err, tt.wantErr)
		}
		if tt.wantErr && !errors.Is(err, errWrite) {
			t.Fatalf("%s: err = %v, want it to wrap %v", tt.name, err, errWrite)
		}
		if buf.String() != tt.wantTable {
			t.Fatalf("%s: table written:\n%q\nwant:\n%q", tt.name, buf.String(), tt.wantTable)
		}
	}
}

// TestU32Layout checks the u32 entry point, addresses and data size of a valid
// layout, and that an entry point or blob outside the 32-bit address space is
// an error. The last address is an accepted entry point. The blobs at the edge are an accepted blob ending at 4 GiB and an
// empty blob at the last address, and the rejected ones are an empty blob
// above 4 GiB and a blob crossing it. The blob count limit is not tested, because it needs more than 4
// billion blobs. The data size limit uses 4096 blobs sharing one 1 MiB slice,
// which total 2^32 bytes without allocating them, and assumes a 64-bit int.
func TestU32Layout(t *testing.T) {
	blob := func(address uint64, size int) Blob {
		return Blob{Address: address, Data: make([]byte, size)}
	}
	shared := make([]byte, 1<<20)
	tooMuchData := make([]Blob, 4096)
	for i := range tooMuchData {
		tooMuchData[i] = Blob{Data: shared}
	}
	tests := []struct {
		name          string
		entryPoint    uint64
		blobs         []Blob
		wantEntry     uint32
		wantAddresses []uint32
		wantSize      int
		wantErr       string
	}{
		{name: "no blobs", entryPoint: 0x800000, wantEntry: 0x800000},
		{name: "two blobs", entryPoint: 0x800000, blobs: []Blob{blob(0x1000, 4), blob(0x2000, 8)},
			wantEntry: 0x800000, wantAddresses: []uint32{0x1000, 0x2000}, wantSize: 12},
		{name: "blob ends at 4 GiB", entryPoint: 0x800000, blobs: []Blob{blob(1<<32-4, 4)},
			wantEntry: 0x800000, wantAddresses: []uint32{0xfffffffc}, wantSize: 4},
		{name: "empty blob at the last address", entryPoint: 0x800000, blobs: []Blob{blob(1<<32-1, 0)},
			wantEntry: 0x800000, wantAddresses: []uint32{0xffffffff}},
		{name: "entry point at the last address", entryPoint: 1<<32 - 1, wantEntry: 0xffffffff},
		{name: "entry point outside 32 bits", entryPoint: 1 << 32,
			wantErr: "entry point 0x100000000 is outside the 32-bit address space"},
		{name: "blob outside 32 bits", entryPoint: 0x800000, blobs: []Blob{blob(1<<32, 4)},
			wantErr: "memory blob at 0x100000000 with 4 bytes is outside the 32-bit address space"},
		{name: "empty blob outside 32 bits", entryPoint: 0x800000, blobs: []Blob{blob(1<<32, 0)},
			wantErr: "memory blob at 0x100000000 with 0 bytes is outside the 32-bit address space"},
		{name: "blob crosses 4 GiB", entryPoint: 0x800000, blobs: []Blob{blob(1<<32-1, 2)},
			wantErr: "memory blob at 0xffffffff with 2 bytes is outside the 32-bit address space"},
		{name: "data size exceeds u32", entryPoint: 0x800000, blobs: tooMuchData,
			wantErr: "4096 memory blobs with 4294967296 bytes exceed the u32 input limit"},
	}
	for _, tt := range tests {
		entry, addresses, size, err := u32Layout(tt.entryPoint, tt.blobs)
		if expectErr(t, tt.name, err, tt.wantErr) {
			continue
		}
		if entry != tt.wantEntry || !slices.Equal(addresses, tt.wantAddresses) || size != tt.wantSize {
			t.Fatalf("%s: got (%#x, %v, %d), want (%#x, %v, %d)", tt.name,
				entry, addresses, size, tt.wantEntry, tt.wantAddresses, tt.wantSize)
		}
	}
}

// TestEncodeEntryAndCount checks that the entry point and the count are two
// big-endian u32 values, the entry point first.
func TestEncodeEntryAndCount(t *testing.T) {
	tests := []struct {
		name       string
		entryPoint uint32
		count      int
		want       []byte
	}{
		{name: "zero", want: []byte{0, 0, 0, 0, 0, 0, 0, 0}},
		{name: "entry point and count", entryPoint: 0x00800000, count: 3,
			want: []byte{0x00, 0x80, 0x00, 0x00, 0, 0, 0, 3}},
		{name: "byte order", entryPoint: 0x01020304, count: 0x05060708,
			want: []byte{1, 2, 3, 4, 5, 6, 7, 8}},
	}
	for _, tt := range tests {
		got := encodeEntryAndCount(tt.entryPoint, tt.count)
		if !bytes.Equal(got, tt.want) {
			t.Fatalf("%s: bytes = %x, want %x", tt.name, got, tt.want)
		}
	}
}

// TestEncodeBlobTables checks that each blob gets a big-endian address and size
// in the first table, and that the second table is the blob bytes in order.
func TestEncodeBlobTables(t *testing.T) {
	tests := []struct {
		name      string
		addresses []uint32
		blobs     []Blob
		wantTable []byte
		wantData  []byte
	}{
		{name: "no blobs"},
		{name: "one blob", addresses: []uint32{0x1000}, blobs: []Blob{{Data: []byte{1, 2, 3, 4}}},
			wantTable: []byte{0, 0, 0x10, 0, 0, 0, 0, 4}, wantData: []byte{1, 2, 3, 4}},
		{name: "two blobs", addresses: []uint32{0x1000, 0x2000}, blobs: []Blob{
			{Data: []byte{1, 2}}, {Data: []byte{3}},
		}, wantTable: []byte{0, 0, 0x10, 0, 0, 0, 0, 2, 0, 0, 0x20, 0, 0, 0, 0, 1},
			wantData: []byte{1, 2, 3}},
		{name: "empty blob", addresses: []uint32{0x1000}, blobs: []Blob{{}},
			wantTable: []byte{0, 0, 0x10, 0, 0, 0, 0, 0}},
	}
	for _, tt := range tests {
		dataSize := 0
		for _, blob := range tt.blobs {
			dataSize += len(blob.Data)
		}
		table, data := encodeBlobTables(tt.addresses, tt.blobs, dataSize)
		if !bytes.Equal(table, tt.wantTable) {
			t.Fatalf("%s: table = %x, want %x", tt.name, table, tt.wantTable)
		}
		if !bytes.Equal(data, tt.wantData) {
			t.Fatalf("%s: data = %x, want %x", tt.name, data, tt.wantData)
		}
	}
}

// TestBuildInputs checks that the three inputs are keyed by their names, hold
// the given bytes as bit arrays, and that no other input is added.
func TestBuildInputs(t *testing.T) {
	tests := []struct {
		name            string
		entryAndCount   []byte
		offsetsAndSizes []byte
		data            []byte
	}{
		{name: "empty"},
		{name: "filled", entryAndCount: []byte{0, 0x80, 0, 0, 0, 0, 0, 1},
			offsetsAndSizes: []byte{0, 0, 0x10, 0, 0, 0, 0, 4}, data: []byte{1, 2, 3, 4}},
	}
	for _, tt := range tests {
		inputs := buildInputs(tt.entryAndCount, tt.offsetsAndSizes, tt.data)
		want := map[string][]byte{
			EntryPointAndBlobsCountInput: tt.entryAndCount,
			BlobsOffsetAndSizeInput:      tt.offsetsAndSizes,
			BlobsDataInput:               tt.data,
		}
		if len(inputs) != len(want) {
			t.Fatalf("%s: %d inputs, want %d", tt.name, len(inputs), len(want))
		}
		for name, wantBytes := range want {
			arr, ok := inputs[name]
			if !ok {
				t.Fatalf("%s: input %s is missing", tt.name, name)
			}
			if !bytes.Equal(arr.Bytes(), wantBytes) || arr.Len() != uint(8*len(wantBytes)) {
				t.Fatalf("%s: input %s = %x with %d bits, want %x with %d bits", tt.name, name,
					arr.Bytes(), arr.Len(), wantBytes, 8*len(wantBytes))
			}
		}
	}
}

// TestEncodeExecutableBits checks that each blob gets one bit, set when the
// blob is executable, with blob 0 in the top bit of the first byte. The bitmap
// has one byte per eight blobs, rounded up: 8 blobs fit in one byte, 9 need
// two, and 16 still need two.
func TestEncodeExecutableBits(t *testing.T) {
	tests := []struct {
		name       string
		count      int   // number of blobs
		executable []int // indexes of the executable blobs
		want       []byte
	}{
		{name: "no blobs"},
		{name: "one data blob", count: 1, want: []byte{0x00}},
		{name: "one executable blob", count: 1, executable: []int{0}, want: []byte{0x80}},
		{name: "last of 8 blobs", count: 8, executable: []int{7}, want: []byte{0x01}},
		{name: "first and last of 9 blobs", count: 9, executable: []int{0, 8}, want: []byte{0x80, 0x80}},
		{name: "ninth and last of 16 blobs", count: 16, executable: []int{8, 15}, want: []byte{0x00, 0x81}},
	}
	for _, tt := range tests {
		blobs := make([]Blob, tt.count)
		for _, i := range tt.executable {
			blobs[i].Executable = true
		}
		got := encodeExecutableBits(blobs)
		if !bytes.Equal(got, tt.want) {
			t.Fatalf("%s: bits = %x, want %x", tt.name, got, tt.want)
		}
	}
}

// TestEncodeInputsInternal checks the inputs of a program blob at 0x800000 and an extra
// blob at 0x1000, which sorts first. The executable input is present only with
// includeExecutable, and the blob names do not change the inputs. Each failing
// step is an error with nil inputs: the ranges, the sections writer and the
// 32-bit address space. The blob count and data size limit is tested in
// TestU32Layout.
func TestEncodeInputsInternal(t *testing.T) {
	programBlobs := []Blob{{Address: 0x00800000, Data: testText, Name: ".text", Executable: true}}
	program := Program{EntryPoint: 0x00800000, Blobs: programBlobs}
	additional := []Blob{{Address: 0x1000, Data: []byte{0xaa, 0xbb}}}
	// wantInputs holds the expected bytes. The extra blob is first, so the
	// executable bits are 0 then 1, padded with zeros: 0b01000000.
	wantInputs := func(executable []byte) map[string][]byte {
		want := map[string][]byte{
			EntryPointAndBlobsCountInput: {0x00, 0x80, 0, 0, 0, 0, 0, 2},
			BlobsOffsetAndSizeInput:      {0, 0, 0x10, 0, 0, 0, 0, 2, 0, 0x80, 0, 0, 0, 0, 0, 4},
			BlobsDataInput:               {0xaa, 0xbb, 0x97, 0x02, 0, 0},
		}
		if executable != nil {
			want[BlobsExecutableInput] = executable
		}
		return want
	}
	tests := []struct {
		name       string
		program    Program
		additional []Blob
		cfg        config
		want       map[string][]byte
		wantErr    string
	}{
		{name: "without executable", program: program, additional: additional, want: wantInputs(nil)},
		{name: "with executable", program: program, additional: additional,
			cfg: config{includeExecutable: true}, want: wantInputs([]byte{0x40})},
		{name: "blob names do not matter",
			program:    Program{EntryPoint: 0x00800000, Blobs: []Blob{{Address: 0x00800000, Data: testText, Name: "other"}}},
			additional: []Blob{{Address: 0x1000, Data: []byte{0xaa, 0xbb}, Name: "extra"}},
			want:       wantInputs(nil)},
		{name: "ranges overlap", program: program,
			additional: []Blob{{Address: 0x00800002, Data: []byte{1, 2}}},
			wantErr:    "memory blob at 0x800002 overlaps blob at 0x800000 ending at 0x800004"},
		{name: "sections writer fails", program: program, additional: additional,
			cfg: config{sectionsWriter: errWriter{}}, wantErr: "writing sections: write failed"},
		{name: "entry point outside 32 bits", additional: additional,
			program: Program{EntryPoint: 1 << 32, Blobs: programBlobs},
			wantErr: "entry point 0x100000000 is outside the 32-bit address space"},
	}
	for _, tt := range tests {
		inputs, err := encodeInputs(tt.program, tt.additional, tt.cfg)
		if expectErr(t, tt.name, err, tt.wantErr) {
			if inputs != nil {
				t.Fatalf("%s: inputs = %v on error, want nil", tt.name, inputs)
			}
			continue
		}
		if len(inputs) != len(tt.want) {
			t.Fatalf("%s: %d inputs, want %d", tt.name, len(inputs), len(tt.want))
		}
		for name, wantBytes := range tt.want {
			arr, ok := inputs[name]
			if !ok {
				t.Fatalf("%s: input %s is missing", tt.name, name)
			}
			if !bytes.Equal(arr.Bytes(), wantBytes) {
				t.Fatalf("%s: input %s = %x, want %x", tt.name, name, arr.Bytes(), wantBytes)
			}
		}
	}
}

// ------------------------------------------------------------
// applyInputOptions
// ------------------------------------------------------------

// TestApplyInputOptions checks that the options set the encoding config, and
// that a nil option or a failing option is an error. WithMaxDecodedRecords is
// an error too, whatever its value, because encoding does not have this option.
func TestApplyInputOptions(t *testing.T) {
	buf := &bytes.Buffer{}
	tests := []struct {
		name    string
		options []Option
		want    config
		wantErr string
	}{
		{name: "no options", want: config{}},
		{name: "include executable", options: []Option{WithIncludeExecutable()},
			want: config{includeExecutable: true}},
		{name: "sections writer", options: []Option{WithSectionsWriter(buf)},
			want: config{sectionsWriter: buf}},
		{name: "both options", options: []Option{WithIncludeExecutable(), WithSectionsWriter(buf)},
			want: config{includeExecutable: true, sectionsWriter: buf}},
		{name: "nil option", options: []Option{nil}, wantErr: "applying input option: nil option"},
		{name: "failing option", options: []Option{WithSectionsWriter(nil)},
			wantErr: "applying input option: sections writer is nil"},
		{name: "record cap", options: []Option{WithMaxDecodedRecords(5)},
			wantErr: "applying input option: WithMaxDecodedRecords does not apply to EncodeInputs"},
		{name: "record cap of zero", options: []Option{WithIncludeExecutable(), WithMaxDecodedRecords(0)},
			wantErr: "applying input option: WithMaxDecodedRecords does not apply to EncodeInputs"},
	}
	for _, tt := range tests {
		got, err := applyInputOptions(tt.options)
		if expectErr(t, tt.name, err, tt.wantErr) {
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("%s: config = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

// ------------------------------------------------------------
// EncodeInputs
// ------------------------------------------------------------

// TestEncodeInputs checks that the options are applied, with the executable
// input added by WithIncludeExecutable, and that an error from the options is
// returned with nil inputs. The returned bytes do not alias the blob data:
// clearing them leaves the program and additional blobs unchanged. The option
// errors themselves are tested in TestApplyInputOptions.
func TestEncodeInputs(t *testing.T) {
	tests := []struct {
		name       string
		additional bool // add a second blob, which sorts before the program blob
		options    []Option
		wantInputs int
		wantErr    string
	}{
		{name: "no options", wantInputs: 3},
		{name: "with executable", options: []Option{WithIncludeExecutable()}, wantInputs: 4},
		{name: "program and additional blob", additional: true, wantInputs: 3},
		{name: "option error", options: []Option{nil}, wantErr: "applying input option: nil option"},
	}
	for _, tt := range tests {
		program := Program{EntryPoint: 0x00800000, Blobs: []Blob{
			{Address: 0x00800000, Data: bytes.Clone(testText), Name: ".text", Executable: true},
		}}
		var additional []Blob
		if tt.additional {
			additional = []Blob{{Address: 0x1000, Data: []byte{0xaa, 0xbb}}}
		}
		wantProgram := bytes.Clone(program.Blobs[0].Data)

		inputs, err := EncodeInputs(program, additional, tt.options...)
		if expectErr(t, tt.name, err, tt.wantErr) {
			if inputs != nil {
				t.Fatalf("%s: inputs = %v on error, want nil", tt.name, inputs)
			}
			continue
		}
		if len(inputs) != tt.wantInputs {
			t.Fatalf("%s: %d inputs, want %d", tt.name, len(inputs), tt.wantInputs)
		}
		for _, array := range inputs {
			clear(array.Bytes())
		}
		if !bytes.Equal(program.Blobs[0].Data, wantProgram) {
			t.Fatalf("%s: program blob = %x after clearing the inputs, want %x",
				tt.name, program.Blobs[0].Data, wantProgram)
		}
		if tt.additional && !bytes.Equal(additional[0].Data, []byte{0xaa, 0xbb}) {
			t.Fatalf("%s: additional blob = %x after clearing the inputs, want aabb",
				tt.name, additional[0].Data)
		}
	}
}

// ------------------------------------------------------------
// DecodedProgram.EncodeInputs
// ------------------------------------------------------------

// TestEncodeInstructionBase checks that the instruction base is encoded as a
// 32-bit big-endian value, with leading zero bytes kept.
func TestEncodeInstructionBase(t *testing.T) {
	tests := []struct {
		name string
		base uint64
		want []byte
	}{
		{name: "zero", base: 0, want: []byte{0x00, 0x00, 0x00, 0x00}},
		{name: "one byte", base: 0x12, want: []byte{0x00, 0x00, 0x00, 0x12}},
		{name: "typical", base: 0x00800000, want: []byte{0x00, 0x80, 0x00, 0x00}},
		{name: "all different bytes", base: 0x11223344, want: []byte{0x11, 0x22, 0x33, 0x44}},
		{name: "largest", base: math.MaxUint32, want: []byte{0xff, 0xff, 0xff, 0xff}},
	}
	for _, tt := range tests {
		got := encodeInstructionBase(tt.base)
		if got.Len() != 32 {
			t.Fatalf("%s: Len() = %d, want 32", tt.name, got.Len())
		}
		if !bytes.Equal(got.Bytes(), tt.want) {
			t.Fatalf("%s: Bytes() = %x, want %x", tt.name, got.Bytes(), tt.want)
		}
	}
}

// TestEncodeDecodedRows checks that the exact length of the rows is preserved:
// only whole 87-bit rows are kept. The cases cover every alignment of the last
// byte, from 0 to 7 padding bits. A partial row is dropped and the padding bits
// of the last byte are cleared.
// It also checks that the result is a copy in both directions:
// changing the input afterwards does not change the result, and changing the result
// does not change the input.
func TestEncodeDecodedRows(t *testing.T) {
	tests := []struct {
		name     string
		size     int // bytes in the decoded rows
		wantBits uint
	}{
		{name: "empty", size: 0, wantBits: 0},
		{name: "less than one row", size: 10, wantBits: 0},
		{name: "one row, 1 padding bit", size: 11, wantBits: 87},
		{name: "two rows, 2 padding bits", size: 22, wantBits: 174},
		{name: "three rows, 3 padding bits", size: 33, wantBits: 261},
		{name: "four rows, 4 padding bits", size: 44, wantBits: 348},
		{name: "five rows, 5 padding bits", size: 55, wantBits: 435},
		{name: "six rows, 6 padding bits", size: 66, wantBits: 522},
		{name: "seven rows, 7 padding bits", size: 77, wantBits: 609},
		{name: "eight rows, byte aligned", size: 87, wantBits: 696},
		{name: "eight rows and a partial row", size: 88, wantBits: 696},
	}
	for _, tt := range tests {
		decoded := make([]byte, tt.size)
		for i := range decoded {
			decoded[i] = byte(i + 1)
		}
		want := bytes.Clone(decoded[:(tt.wantBits+7)/8])
		if padding := tt.wantBits % 8; padding != 0 {
			want[len(want)-1] &= 0xff << (8 - padding)
		}
		got := encodeDecodedRows(decoded)
		if got.Len() != tt.wantBits {
			t.Fatalf("%s: Len() = %d, want %d", tt.name, got.Len(), tt.wantBits)
		}
		if !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("%s: Bytes() = %x, want %x", tt.name, got.Bytes(), want)
		}
		for i := range decoded {
			decoded[i] = 0xff
		}
		if !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("%s: Bytes() changed with the input: got %x, want %x", tt.name, got.Bytes(), want)
		}
		// The input is now all 0xff. Clearing the result must leave it so.
		clear(got.Bytes())
		if !bytes.Equal(decoded, bytes.Repeat([]byte{0xff}, tt.size)) {
			t.Fatalf("%s: input changed with the result: got %x", tt.name, decoded)
		}
	}
}

// TestDecodedProgramEncodeInputs checks that EncodeInputs returns exactly the
// instruction base and the decoded rows, each under its own input name. How each
// one is encoded is tested in TestEncodeInstructionBase and TestEncodeDecodedRows.
// It also checks that every call returns fresh bytes: clearing the bytes of one
// result changes neither a later call nor the program, which a cached program
// relies on when it is encoded for every job.
func TestDecodedProgramEncodeInputs(t *testing.T) {
	tests := []struct {
		name    string
		program DecodedProgram
	}{
		{name: "empty program", program: DecodedProgram{}},
		{name: "one row", program: DecodedProgram{
			InstructionBase: 0x2000,
			Decoded:         []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
		}},
		{name: "two rows", program: DecodedProgram{
			InstructionBase: 0x00800000,
			Decoded:         bytes.Repeat([]byte{0xa5}, 22),
		}},
	}
	for _, tt := range tests {
		want := map[string]bit.Array{
			InstructionBaseInput: encodeInstructionBase(tt.program.InstructionBase),
			DecodedInput:         encodeDecodedRows(tt.program.Decoded),
		}
		got := tt.program.EncodeInputs()
		if len(got) != len(want) {
			t.Fatalf("%s: %d inputs, want %d", tt.name, len(got), len(want))
		}
		for name, wantArray := range want {
			gotArray, ok := got[name]
			if !ok {
				t.Fatalf("%s: input %s is missing", tt.name, name)
			}
			if !gotArray.Equals(wantArray) {
				t.Fatalf("%s: input %s = %s, want %s", tt.name, name, gotArray.String(), wantArray.String())
			}
		}
		original := bytes.Clone(tt.program.Decoded)
		for _, array := range got {
			clear(array.Bytes())
		}
		again := tt.program.EncodeInputs()
		for name, wantArray := range want {
			if !again[name].Equals(wantArray) {
				t.Fatalf("%s: input %s of a later call changed with an earlier result", tt.name, name)
			}
		}
		if !bytes.Equal(tt.program.Decoded, original) {
			t.Fatalf("%s: program Decoded changed with a result: got %x, want %x",
				tt.name, tt.program.Decoded, original)
		}
	}
}

// TestPredecodeEncodeInputsRowLength checks the decoded input of a real
// Predecode for 0 to 8 records: the predecoder writes records × 87 bits, and the
// encoded input holds exactly that many bits, with the padding of the final
// byte dropped. TestEncodeDecodedRows checks the same on hand-built bytes.
func TestPredecodeEncodeInputsRowLength(t *testing.T) {
	addi := []byte{0x93, 0x00, 0x10, 0x00} // addi x1, x0, 1
	for records := 0; records <= 8; records++ {
		decoded, err := Predecode(Program{Blobs: []Blob{{
			Address: 0x1000, Data: bytes.Repeat(addi, records), Executable: true,
		}}})
		if err != nil {
			t.Fatalf("%d records: Predecode() error = %v", records, err)
		}
		if got, want := len(decoded.Decoded), (records*87+7)/8; got != want {
			t.Fatalf("%d records: %d decoded bytes, want %d", records, got, want)
		}
		input := decoded.EncodeInputs()[DecodedInput]
		if got, want := input.Len(), uint(records*87); got != want {
			t.Fatalf("%d records: input has %d bits, want %d", records, got, want)
		}
		want := bit.NewArray(append([]byte(nil), decoded.Decoded...), uint(records*87), bit.BigEndian)
		if !input.Equals(want) {
			t.Fatalf("%d records: input = %s, want %s", records, input.String(), want.String())
		}
	}
}

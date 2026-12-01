package predecoding

import (
	"bytes"
	"io"
	"testing"
)

// ------------------------------------------------------------
// APPLY OPTIONS
// ------------------------------------------------------------

// TestWithMaxDecodedRecords checks that the returned option sets the cap in the
// config, replacing what was there, marks the cap as set, and returns no error.
// A cap of zero is marked as set too.
func TestWithMaxDecodedRecords(t *testing.T) {
	tests := []struct {
		name   string
		option Option
		want   uint64
	}{
		{name: "zero", option: WithMaxDecodedRecords(0), want: 0},
		{name: "one", option: WithMaxDecodedRecords(1), want: 1},
		{name: "default", option: WithMaxDecodedRecords(DefaultMaxDecodedRecords), want: DefaultMaxDecodedRecords},
		{name: "largest", option: WithMaxDecodedRecords(^uint64(0)), want: ^uint64(0)},
	}
	for _, tt := range tests {
		cfg := config{maxDecodedRecords: 7}
		if err := tt.option(&cfg); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if cfg.maxDecodedRecords != tt.want || !cfg.maxDecodedRecordsSet {
			t.Fatalf("%s: config = %+v, want maxDecodedRecords=%d and maxDecodedRecordsSet=true",
				tt.name, cfg, tt.want)
		}
	}
}

// TestWithIncludeExecutable checks that the returned option sets
// includeExecutable, returns no error, and leaves the other fields alone. The
// cases cover an unset and an already-set config.
func TestWithIncludeExecutable(t *testing.T) {
	tests := []struct {
		name  string
		start bool
	}{
		{name: "unset", start: false},
		{name: "already set", start: true},
	}
	for _, tt := range tests {
		cfg := config{maxDecodedRecords: 7, includeExecutable: tt.start}
		if err := WithIncludeExecutable()(&cfg); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if !cfg.includeExecutable || cfg.maxDecodedRecords != 7 || cfg.maxDecodedRecordsSet || cfg.sectionsWriter != nil {
			t.Fatalf("%s: config = %+v, want includeExecutable=true and other fields unchanged", tt.name, cfg)
		}
	}
}

// TestWithSectionsWriter checks that a non-nil writer is stored in the config
// and a nil writer is rejected. A rejected option leaves the config unchanged.
func TestWithSectionsWriter(t *testing.T) {
	var buf bytes.Buffer
	tests := []struct {
		name    string
		writer  io.Writer
		want    io.Writer
		wantErr bool
	}{
		{name: "buffer is stored", writer: &buf, want: &buf},
		{name: "nil is rejected", writer: nil, wantErr: true},
	}
	for _, tt := range tests {
		cfg := config{maxDecodedRecords: 7}
		err := WithSectionsWriter(tt.writer)(&cfg)
		if (err != nil) != tt.wantErr {
			t.Fatalf("%s: err = %v, wantErr = %v", tt.name, err, tt.wantErr)
		}
		if cfg.sectionsWriter != tt.want || cfg.maxDecodedRecords != 7 || cfg.maxDecodedRecordsSet || cfg.includeExecutable {
			t.Fatalf("%s: config = %+v, want sectionsWriter=%v and other fields unchanged",
				tt.name, cfg, tt.want)
		}
	}
}

// TestApplyOptions checks the config built from a list of options. Without
// options the default cap is kept. With every option, the cap is overwritten and
// the other fields are set. A nil option and an option that fails are errors, and
// the config returned with an error is empty.
func TestApplyOptions(t *testing.T) {
	var buf bytes.Buffer
	tests := []struct {
		name    string
		options []Option
		want    config
		wantErr string
	}{
		{name: "no options", want: config{maxDecodedRecords: DefaultMaxDecodedRecords}},
		{name: "all options", options: []Option{
			WithMaxDecodedRecords(5), WithIncludeExecutable(), WithSectionsWriter(&buf),
		}, want: config{maxDecodedRecords: 5, maxDecodedRecordsSet: true, includeExecutable: true, sectionsWriter: &buf}},
		{name: "nil option", options: []Option{WithIncludeExecutable(), nil},
			wantErr: "applying predecoding option: nil option"},
		{name: "option error", options: []Option{WithIncludeExecutable(), WithSectionsWriter(nil)},
			wantErr: "applying predecoding option: sections writer is nil"},
	}
	for _, tt := range tests {
		got, err := applyOptions(tt.options)
		// The config is checked even on an error, where it must be empty.
		expectErr(t, tt.name, err, tt.wantErr)
		if got != tt.want {
			t.Fatalf("%s: config = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

// ------------------------------------------------------------
// BitArrayFromBytes
// ------------------------------------------------------------

// TestBitArrayFromBytes checks that the array holds eight bits per byte, and
// that its bytes are the input bytes.
func TestBitArrayFromBytes(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
	}{
		{name: "no bytes", input: nil},
		{name: "one byte", input: []byte{0xa5}},
		{name: "two bytes", input: []byte{0x12, 0x34}},
	}
	for _, tt := range tests {
		got := BitArrayFromBytes(tt.input...)
		if want := uint(len(tt.input) * 8); got.Len() != want {
			t.Fatalf("%s: Len() = %d, want %d", tt.name, got.Len(), want)
		}
		if !bytes.Equal(got.Bytes(), tt.input) {
			t.Fatalf("%s: Bytes() = %x, want %x", tt.name, got.Bytes(), tt.input)
		}
	}
}

// ------------------------------------------------------------
// WriteBits
// ------------------------------------------------------------

// writeBitsOracle appends the low width bits of val, most-significant bit first.
// Bits are taken by division by two, so this does not use the shifts writeBits uses.
func writeBitsOracle(val uint64, width int) ([]byte, int) {
	var out []byte
	place := uint64(1)
	for i := 1; i < width; i++ {
		place *= 2
	}
	nbits := 0
	for i := width - 1; i >= 0; i-- {
		bit := (val / place) % 2
		if place > 1 {
			place /= 2
		}
		if nbits%8 == 0 {
			out = append(out, 0)
		}
		if bit == 1 {
			out[nbits/8] |= [8]byte{128, 64, 32, 16, 8, 4, 2, 1}[nbits%8]
		}
		nbits++
	}
	return out, nbits
}

// TestWriteBits checks every width up to 16 and every value in that width.
// The same value is also written with every bit above width set. The packed
// bytes must match the low width bits only.
func TestWriteBits(t *testing.T) {
	for width := 0; width <= 16; width++ {
		for low := uint64(0); low < uint64(1)<<uint(width); low++ {
			for _, val := range []uint64{low, low | (^uint64(0) << uint(width))} {
				var w bitWriter
				w.writeBits(val, width)
				want, n := writeBitsOracle(low, width)
				if w.nbits != n || !bytes.Equal(w.buf, want) {
					t.Fatalf("writeBits(%#x, %d) nbits=%d buf=%x, want nbits=%d buf=%x",
						val, width, w.nbits, w.buf, n, want)
				}
			}
		}
	}
}

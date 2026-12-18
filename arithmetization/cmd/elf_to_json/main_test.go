package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

func TestRunHelp(t *testing.T) {
	for _, argument := range []string{"-h", "--help"} {
		t.Run(argument, func(t *testing.T) {
			var output, errorOutput bytes.Buffer
			if err := run([]string{argument}, &output, &errorOutput); err != nil {
				t.Fatalf("run(%s) error = %v", argument, err)
			}
			if output.Len() != 0 {
				t.Errorf("run(%s) stdout = %q, want empty", argument, output.String())
			}
			for _, text := range []string{
				"Convert a RISC-V ELF",
				"elf_to_json [options] <elf-file> <input> [input-offset]",
				"default: 0x08800000",
				"-help",
				"-h",
			} {
				if !strings.Contains(errorOutput.String(), text) {
					t.Errorf("run(%s) help omitted %q:\n%s", argument, text, errorOutput.String())
				}
			}
		})
	}
}

func TestRunMissingArgumentsShowsUsage(t *testing.T) {
	var output, errorOutput bytes.Buffer
	err := run(nil, &output, &errorOutput)
	if err == nil || !strings.Contains(err.Error(), "expected 2 or 3 positional arguments") {
		t.Fatalf("run(nil) error = %v, want positional argument error", err)
	}
	if !strings.Contains(errorOutput.String(), "Usage:") {
		t.Fatalf("run(nil) stderr omitted usage:\n%s", errorOutput.String())
	}
}

func TestParseHexInputReversesBytes(t *testing.T) {
	got, err := parseHexInput("0x0102ff")
	if err != nil {
		t.Fatalf("parseHexInput() error = %v", err)
	}
	if want := []byte{0xff, 0x02, 0x01}; !bytes.Equal(got, want) {
		t.Fatalf("parseHexInput() = %x, want %x", got, want)
	}
}

func TestParseInput(t *testing.T) {
	tempDir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(tempDir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return "@" + path
	}
	tests := []struct {
		name        string
		argument    string
		want        []byte
		wantOptions int
		wantError   string
	}{
		{name: "hex file", argument: write("input.hex", []byte("0x0102\n")), want: []byte{2, 1}},
		{name: "ssz file", argument: write("input.ssz", []byte{1, 2}), want: []byte{1, 2}, wantOptions: 2},
		{name: "bin file", argument: write("input.bin", []byte{3, 4}), want: []byte{3, 4}},
		{name: "unsupported file", argument: write("input.data", []byte{1}), wantError: "expected .hex, .ssz, or .bin"},
		{name: "inline hex", argument: "0x0102", want: []byte{2, 1}},
		{name: "inline binary", argument: "hello", want: []byte("hello")},
		{name: "non-at ssz is inline", argument: "input.ssz", want: []byte("input.ssz")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseInput(test.argument)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("parseInput() error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseInput() error = %v", err)
			}
			if !bytes.Equal(got.data, test.want) || len(got.options) != test.wantOptions {
				t.Fatalf("parseInput() = {%x, %d options}, want {%x, %d options}", got.data, len(got.options), test.want, test.wantOptions)
			}
		})
	}
}

func TestInputBlobsUsesOptionalLengthPrefix(t *testing.T) {
	blobs, err := inputBlobs(0x1000, inputBytes{
		data: []byte{1, 2},
		options: []predecoding.DataOption{
			predecoding.WithName("ssz"),
			predecoding.WithLengthPrefix(),
		},
	})
	if err != nil {
		t.Fatalf("inputBlobs() error = %v", err)
	}
	if len(blobs) != 2 || blobs[0].Name != "ssz_length" || blobs[1].Name != "ssz_payload" {
		t.Fatalf("inputBlobs() = %#v, want named length and payload blobs", blobs)
	}

	raw, err := inputBlobs(0x1000, inputBytes{data: []byte{1, 2}})
	if err != nil {
		t.Fatalf("inputBlobs(raw) error = %v", err)
	}
	if len(raw) != 1 || !bytes.Equal(raw[0].Data, []byte{1, 2}) {
		t.Fatalf("inputBlobs(raw) = %#v, want one unframed blob", raw)
	}
}

func TestParseInputOffset(t *testing.T) {
	got, err := parseInputOffset([]string{"guest.elf", "input"})
	if err != nil {
		t.Fatalf("parseInputOffset(default) error = %v", err)
	}
	if got != predecoding.DefaultInputOrigin {
		t.Fatalf("parseInputOffset(default) = %#x, want %#x", got, predecoding.DefaultInputOrigin)
	}
	got, err = parseInputOffset([]string{"guest.elf", "input", "0x1234"})
	if err != nil {
		t.Fatalf("parseInputOffset(explicit) error = %v", err)
	}
	if got != 0x1234 {
		t.Fatalf("parseInputOffset(explicit) = %#x, want 0x1234", got)
	}
}

func TestBoolEnv(t *testing.T) {
	t.Setenv("ELF2JSON_TEST_BOOL", "true")
	got, err := boolEnv("ELF2JSON_TEST_BOOL")
	if err != nil || !got {
		t.Fatalf("boolEnv(true) = %v, %v", got, err)
	}
	t.Setenv("ELF2JSON_TEST_BOOL", "invalid")
	if _, err := boolEnv("ELF2JSON_TEST_BOOL"); err == nil {
		t.Fatal("boolEnv(invalid) error = nil")
	}
}

func TestWriteJSONPreservesPartialByte(t *testing.T) {
	inputs := map[string]bit.Array{
		predecoding.EntryPointAndBlobsCountInput: mustDecodeHex(t, "0080000000000002"),
		predecoding.BlobsOffsetAndSizeInput: mustDecodeHex(t, "0080000000000004"+
			"0880000000000001"),
		predecoding.BlobsExecutableInput: predecoding.BitArrayFromBytes(0x80),
		predecoding.BlobsDataInput:       predecoding.BitArrayFromBytes(1, 2, 3, 4, 5),
		predecoding.InstructionBaseInput: mustDecodeHex(t, "00800000"),
		predecoding.DecodedInput:         bit.NewArray([]byte{0xaa, 0xba}, 15, bit.BigEndian),
	}
	var output bytes.Buffer
	if err := writeJSON(&output, inputs); err != nil {
		t.Fatalf("writeJSON() error = %v", err)
	}
	var encoded map[string]string
	if err := json.Unmarshal(output.Bytes(), &encoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	decoded, err := bit.ParseArray(strings.TrimPrefix(encoded[predecoding.DecodedInput], "0x"))
	if err != nil {
		t.Fatalf("invalid decoded input: %v", err)
	}
	if !decoded.Equals(inputs[predecoding.DecodedInput]) {
		t.Fatalf("decoded input lost bits or bit length: %s", decoded.String())
	}
}

func mustDecodeHex(t *testing.T, value string) bit.Array {
	t.Helper()
	decoded, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return predecoding.BitArrayFromBytes(decoded...)
}

func TestPadLastBlob(t *testing.T) {
	tests := []struct {
		name       string
		executable bool
		data       []byte
		want       []byte
	}{
		{name: "executable gets NOP bytes", executable: true, data: []byte{1, 2, 3, 4, 5}, want: []byte{1, 2, 3, 4, 5, 0x13, 0x00, 0x00}},
		{name: "data gets zeros", data: []byte{1, 2, 3}, want: []byte{1, 2, 3, 0}},
		{name: "aligned is unchanged", executable: true, data: []byte{1, 2, 3, 4}, want: []byte{1, 2, 3, 4}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			first := []byte{9, 9}
			data := slices.Clone(test.data)
			blobs := []predecoding.Blob{
				{Address: 0x2000, Data: data, Executable: test.executable},
				{Address: 0x1000, Data: first},
			}
			got := padLastBlob(blobs)
			if got[0].Address != 0x2000 || !bytes.Equal(got[0].Data, test.want) {
				t.Fatalf("last blob = %#x %x, want %#x %x", got[0].Address, got[0].Data, 0x2000, test.want)
			}
			if got[1].Address != 0x1000 || !bytes.Equal(got[1].Data, first) {
				t.Fatalf("other blob = %#x %x, want unchanged", got[1].Address, got[1].Data)
			}
			if !bytes.Equal(blobs[0].Data, test.data) {
				t.Fatalf("input blob modified: %x", blobs[0].Data)
			}
		})
	}
	if got := padLastBlob(nil); len(got) != 0 {
		t.Fatalf("padLastBlob(nil) = %#v, want empty", got)
	}
}

func TestPadInputKeepsLengthPrefix(t *testing.T) {
	blobs, err := inputBlobs(0x1000, inputBytes{
		data:    []byte{1, 2, 3},
		options: []predecoding.DataOption{predecoding.WithLengthPrefix()},
	})
	if err != nil {
		t.Fatalf("inputBlobs() error = %v", err)
	}
	blobs = padLastBlob(blobs)
	if !bytes.Equal(blobs[0].Data, []byte{3, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("length prefix = %x, want original length 3", blobs[0].Data)
	}
	if !bytes.Equal(blobs[1].Data, []byte{1, 2, 3, 0}) {
		t.Fatalf("payload = %x, want zero padding", blobs[1].Data)
	}
	if err := checkWordSizedBlobs(blobs); err != nil {
		t.Fatalf("checkWordSizedBlobs() error = %v", err)
	}
}

func TestCheckWordSizedBlobsRejectsUnalignedBlob(t *testing.T) {
	err := checkWordSizedBlobs(
		[]predecoding.Blob{{Address: 0x1000, Data: []byte{1, 2}, Name: ".rodata"}},
		[]predecoding.Blob{{Address: 0x2000, Data: []byte{1, 2, 3, 4}}},
	)
	if err == nil || !strings.Contains(err.Error(), ".rodata") {
		t.Fatalf("checkWordSizedBlobs() error = %v, want .rodata size error", err)
	}
}

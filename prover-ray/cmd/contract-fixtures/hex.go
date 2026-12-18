package main

// This file sets how the tool's byte values appear in JSON. By default,
// encoding/json writes a [32]byte as an array of 32 numbers and a []byte as
// base64; the Hardhat tests and the prover responses expect 0x-prefixed hex.
// hash32, address and hexBytes implement json.Marshaler (and, for the two
// fixed-size types, json.Unmarshaler, which also checks the length). They are
// used throughout the tool: the generator's state, the fixture files it
// writes, and the hex in its log lines (hexOf).

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// hash32 and address are fixed-size byte strings, written in JSON as
// 0x-prefixed hex, as the contracts and the prover responses write them.
type (
	hash32  [32]byte
	address [20]byte
)

func (h hash32) MarshalJSON() ([]byte, error)   { return json.Marshal(hexOf(h[:])) }
func (h *hash32) UnmarshalJSON(b []byte) error  { return fixedFromJSON(b, h[:]) }
func (a address) MarshalJSON() ([]byte, error)  { return json.Marshal(hexOf(a[:])) }
func (a *address) UnmarshalJSON(b []byte) error { return fixedFromJSON(b, a[:]) }

func hexOf(b []byte) string { return "0x" + hex.EncodeToString(b) }

func fixedFromJSON(b []byte, dst []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil {
		return fmt.Errorf("%q: %w", s, err)
	}
	if len(raw) != len(dst) {
		return fmt.Errorf("%q: %d bytes, want %d", s, len(raw), len(dst))
	}
	copy(dst, raw)
	return nil
}

// hexBytes is a byte string of any length, written in JSON as 0x-prefixed hex.
type hexBytes []byte

func (b hexBytes) MarshalJSON() ([]byte, error) { return json.Marshal(hexOf(b)) }

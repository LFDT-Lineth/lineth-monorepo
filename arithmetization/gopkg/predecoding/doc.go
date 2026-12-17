// Package predecoding converts executable R5 ELF blobs into the decoded
// instruction table consumed by the R5 arithmetization.
//
// # Overview
//
// The R5 interpreter dispatches on a predecoded instruction table instead of
// decoding opcode fields during every execution step. Predecode consumes a
// Program returned by Load and returns instruction_base plus the packed decoded
// table.
//
// Use PrepareInputs when the ELF is needed only once:
//
//	inputs, err := predecoding.PrepareInputs(elfBytes, payload)
//
// To reuse an ELF, cache the mapping and decoded program:
//
//	program, err := predecoding.Load(elfReader)
//	decoded, err := predecoding.Predecode(program)
//	mapped, err := predecoding.EncodeInputs(program, jobInput)
//	maps.Copy(mapped, decoded.EncodeInputs())
//
// # Files
//
// The package has one file per step:
//
//   - blobs.go: Load and NewData turn the ELF and the guest input data into
//     memory blobs;
//   - predecode.go: Predecode turns the executable blobs into the decoded
//     instruction rows;
//   - encode_inputs.go: EncodeInputs and DecodedProgram.EncodeInputs turn the
//     blobs and the rows into the interpreter inputs;
//   - prepare_inputs.go: PrepareInputs runs the three steps in one call.
//     TraceR5InterpreterInputs traces a subset of those inputs through the
//     compiled R5 binary. TraceVerificationKey predecodes an ELF and traces its
//     decoded input for KoalaBear; TraceVerificationKeyFor does the same for a
//     chosen field and tracing word;
//   - utils.go: the options, bitWriter and BitArrayFromBytes, shared by the
//     files above.
//
// CALL_GRAPH.md shows the calls between them.
//
// # Mapping
//
// Load, in `blobs.go`, reads allocated, file-backed sections contained in
// PT_LOAD segments. Each section becomes a Blob at its ELF virtual address.
// SHT_NOBITS sections, such as .bss, are omitted because R5 memory is
// initialized to zero. Blob data is copied, so the returned Program remains
// valid after the reader is closed.
//
// NewData, also in `blobs.go`, turns the guest input data into blobs.
// WithLengthPrefix implements the length-prefixed ABI used by some Lineth
// guests: an eight-byte little-endian payload length followed by the payload.
// The interpreter itself does not impose this framing. Empty payloads produce
// only the length blob.
//
// # Inputs
//
// EncodeInputs, in `encode_inputs.go`, merges the program blobs with any additional
// blobs and returns raw bytes for these public inputs:
//
//   - entry_point_and_blobs_count: a big-endian u32 entry point and u32 blob count;
//   - blobs_offset_and_size: one big-endian u32 address and u32 size pair per
//     blob, in ascending address order;
//   - blobs_data: all blob bytes concatenated in the same order;
//   - blobs_executable: optional; one bit per blob, MSB first and in the same
//     order, set when the blob holds executable code.
//
// DecodedProgram.EncodeInputs, also in `encode_inputs.go`, adds instruction_base and
// decoded, described under "How the pre-decoding is done".
//
// WithIncludeExecutable adds the blobs_executable input. Its bit for a blob is
// set when the blob comes from an ELF section flagged SHF_EXECINSTR. Only the
// separate predecoding proof reads it, to know which blobs hold the
// instructions it checks against the decoded table. Executable bytes are
// always present in blobs_data; the option controls only this input.
// WithSectionsWriter writes the legacy diagnostic table of indexes, addresses,
// sizes, executable flags, and section names.
//
// # Supported instruction set
//
// The predecoder supports RV64IM:
//
//   - RV64I, the 64-bit base integer instruction set, including the word
//     (`*W`) variants. ECALL and EBREAK are the only SYSTEM instructions.
//   - M, integer multiplication and division.
//   - FENCE (RV64I) and FENCE.I (Zifencei) are accepted and decoded as `NO_OP`,
//     as is every other word with the MISC-MEM opcode.
//   - KECCAK and POSEIDON2 on the custom-1 opcode (see below). They are
//     decoded, but the interpreter does not execute them for now.
//
// No other extension is supported: a word outside the list above, including
// the zero words that fill gaps in the executable span, is decoded as
// `COMPUTE_INVALID`. Predecode does not return an error for it.
//
// # How the pre-decoding is done
//
// Predecode, in `predecode.go`, does this:
//
//  1. Find the code region. Scan executable blobs emitted by
//     `Load` (allocated `SHF_ALLOC` sections inside `PT_LOAD`, with
//     `SHF_EXECINSTR`), and compute the span `[base, end)` with `base` aligned down
//     and `end` up to a 4-byte boundary. Non-loadable exec sections are excluded so
//     pre-decoding matches `blobs_data` / `read_instruction_from_blobs`.
//  2. OOM guard. The tables are *dense* (one record per 4-byte slot in the
//     span), so an implausibly large / non-contiguous span is rejected. The cap is
//     `DefaultMaxDecodedRecords` (16,000,000), overridable with
//     `WithMaxDecodedRecords`. The command maps `ELF2JSON_MAX_DECODED_RECORDS`
//     to that option.
//  3. Flatten to a byte image. Copy each executable blob into a zero-filled
//     buffer so it can be indexed contiguously (gaps read as zero).
//  4. Decode each word. Read the little-endian 32-bit instruction and extract
//     fields with shifts/masks. `classifyInstruction` in `predecode.go` derives the
//     instruction type (`instructionTypeFromOpcode`), applies the semantic
//     `decode*Semantic` map, folds writeback promotion and rd=`x0` no-ops
//     (`checkNoOp`) into a single unified `compute_op`, and `unifiedOperands`
//     packs the operands.
//  5. Bit-pack each record into the `decoded` stream (see below).
//  6. Return a DecodedProgram containing InstructionBase and the packed Decoded
//     bytes.
//
// DecodedProgram.EncodeInputs, in `encode_inputs.go`, then excludes the final-byte
// padding from the logical bit length. elf_to_json serializes that bit array
// as extended hexadecimal, potentially including a partial-byte suffix, for
// the decoded JSON key.
//
// # Bit-packing (the subtle part)
//
// ZkC deserializes `pub input` records by packing each field at its exact bit
// width, *not* rounded up to bytes. The predecoder cannot use a
// byte-aligned hex; it must emit a tightly packed bit stream.
//
// `bitWriter.writeBits(val, width)`, in `utils.go`, appends the low `width`
// bits of `val`, most-significant bit first, into a continuous big-endian bit
// stream. Records are concatenated with no per-record alignment, and the final
// byte is zero-padded in its low bits. DecodedProgram.EncodeInputs, in
// `encode_inputs.go`, wraps the buffer with bit.NewArray using bit.BigEndian and the
// exact record bit length, excluding that padding from the ZkC input.
//
// The field widths come from the semantic types in
// `arithmetization/src/main/common/type.zkc`, so each `decoded` record is the sum
// of its field widths:
//
//	Table     Field widths (bits)                         Record size
//	decoded   compute_op 8, imm 64, rs1 5, rs2 5, rd 5   87 bits
//
// Operand fields not used by a given instruction format are written as zero (e.g.
// `rs2 = 0` for I-type, `rd = 0` for S/B-type); see `unifiedOperands` in `predecode.go`.
//
// Important: if you change a field's type or width in `common/inputs.zkc`,
// update the matching `writeBits` calls in `decodeInstruction` (and vice
// versa). A width or order mismatch silently misaligns the whole stream and the
// interpreter reads garbage.
//
// # Predecoding semantics
//
// The semantic operation, its writeback (`*_WB`) variant,
// and rd=`x0` no-op folding are all encoded directly in `compute_op`.
//
// For I-type the 12-bit immediate, with shift amounts normalized, is
// sign-extended to 64 bits into `imm` at predecoding time.
//
// For S-type the 12-bit store immediate is reassembled
// (`imm[11] :: imm[10:5] :: imm[4:0]`) and sign-extended to 64 bits at
// predecoding time, so the interpreter uses `imm` directly.
//
// For B-type the 13-bit branch offset is reassembled
// (`imm[12] :: imm[11] :: imm[10:5] :: imm[4:1] :: 0`) and sign-extended to 64
// bits at predecoding time, so the interpreter uses `imm` directly.
//
// For J-type the 21-bit jump offset is reassembled
// (`imm[20] :: imm[19:12] :: imm[11] :: imm[10:1] :: 0`) and sign-extended to 64
// bits at predecoding time, so the interpreter uses `imm` directly.
//
// For U-type the upper immediate (`imm[31:12]`, lower 12 bits zeroed) is
// sign-extended to 64 bits at predecoding time into `imm`.
//
// # I-type semantic micro-ops (writeback folded)
//
// For an I-type instruction, the `decoded` record does not replay raw `funct3` /
// opcode bits. Instead, `decodeITypeSemantic` in `predecode.go` maps each I-type
// encoding to:
//
//   - `compute_op` — what to execute. When `rd != x0`, writeback-capable ops
//     use the `*_WB` variant (e.g. `READ8_SGN_WB`, `OP_ADDI_WB`). When `rd == x0`,
//     architecturally inert instructions emit `NO_OP` (0). Control/system
//     ops (`ITYPE_JALR`, `ITYPE_ECALL`, `ITYPE_EBREAK`) keep their semantic op even
//     when `rd == x0`.
//   - `imm`, `rs1`, `rd` — operands (shift amounts are normalized at predecoding time;
//     `imm` is the sign-extended 12-bit immediate)
//
// `checkNoOp` folds the destination register in: when `rd != x0` it promotes
// `JALR` to its `*_WB` variant, and when `rd == x0` inert paths map to `NO_OP`.
//
// At runtime, the interpreter's flat `switch compute_op` handles these cases
// directly. Paired cases share compute logic; `*_WB` arms additionally write
// `registers[rd]`.
//
// Constants for `compute_op` live in `arithmetization/src/main/common/constants.zkc`
// and are mirrored in `predecode.go` (`itypeOpAddiWB`, `itypeJalr`, `itypeJalrWB`, …). See
// `predecode_test.go` for `decodeITypeSemantic` and `checkNoOp` coverage.
//
// # S-type semantic micro-ops (store width folded)
//
// `decodeSTypeSemantic` maps each S-type `funct3` directly to a store-width opcode
// (`STYPE_STORE8`, `STYPE_STORE16`, `STYPE_STORE32`, `STYPE_STORE64`). The store
// offset is sign-extended into `imm` at predecoding time. At runtime, the interpreter's
// flat `switch compute_op` performs the RAM write. Invalid opcodes (including
// `STYPE_INVALID`) are handled by the `default` arm.
//
// # B-type semantic micro-ops
//
// `decodeBTypeSemantic` validates the branch `funct3` and stores it directly as
// the record's `compute_op` (`BRANCH_BEQ`, `BRANCH_BNE`, …). The 13-bit branch
// offset is reassembled and sign-extended into `imm` at predecoding time. At runtime, the
// interpreter's flat `switch compute_op` handles the branch. Invalid opcodes
// (including `BTYPE_INVALID`) are handled by the `default` arm.
//
// # J-type semantic micro-ops (compute + writeback folded)
//
// `decodeJTypeSemantic` maps JAL to base `JTYPE_JAL`; `checkNoOp` selects
// `JTYPE_JAL_WB` when `rd != x0`. The 21-bit jump offset is reassembled and
// sign-extended into `imm` at predecoding time. At runtime, the interpreter's flat
// `switch compute_op` has separate `JTYPE_JAL` and `JTYPE_JAL_WB` cases; the `_WB`
// case additionally writes the link address to `registers[rd]`. Invalid opcodes
// (including `JTYPE_INVALID`) are handled by the `default` arm.
//
// # U-type semantic micro-ops (writeback folded)
//
// `decodeUTypeSemantic` maps LUI/AUIPC directly to their `UTYPE_*_WB` compute
// ops; `checkNoOp` collapses them to `NO_OP` when `rd == x0`.
// The upper immediate is sign-extended into `imm` at predecoding time. At runtime, the
// interpreter's flat `switch compute_op` handles `UTYPE_*_WB` cases. Invalid
// opcodes (including `UTYPE_INVALID`) are handled by the `default` arm.
//
// # R-type semantic micro-ops (writeback folded)
//
// For an R-type instruction, the `decoded` record does not replay raw `funct3` /
// `funct7` / opcode bits. Instead, `decodeRTypeSemantic` maps each R-type encoding
// directly to its `RTYPE_*_WB` compute op; `checkNoOp` collapses it to
// `NO_OP` when `rd == x0` (except Custom-1 precompiles, which always
// keep their semantic op). Custom-1 precompiles (`RTYPE_KECCAK`, `RTYPE_POSEIDON2`)
// have no `_WB` variant and return early after the precompile side effects.
//
// # Custom-1 precompiles (`opcode` = `0b0101011`)
//
// Both use `funct7 = 0b0000000`. `decodeRTypeSemantic` discriminates on `funct3`:
//
//	funct3  compute_op                    Runtime handler
//	0b000   rtypeOpKeccak (RTYPE_KECCAK, 53)      keccak(...)
//	0b001   rtypeOpPoseidon2 (RTYPE_POSEIDON2, 54) poseidon2(...)
//
// Any other `(funct3, funct7)` pair on Custom-1 maps to `COMPUTE_INVALID`
// (255) in the `decoded` table.
//
// At runtime, the interpreter's flat `switch compute_op` handles the base `RTYPE_*`
// cases and the `RTYPE_*_WB` cases in `interpreter.zkc`; the `_WB` arms additionally
// write `registers[rd]`. When `rd != x0`, `Predecode` emits the `*_WB`
// `compute_op`; Custom-1 precompiles have no `_WB` variant.
//
// Constants for R-type `compute_op` and Custom-1 `funct3`/`funct7` live in
// `arithmetization/src/main/common/constants.zkc` and are mirrored in `predecode.go`
// (`rtypeOpAddWB`, `rtypeOpKeccak`, `rtypeOpPoseidon2`, …). Named
// `FUNCT3_*` / `FUNCT7_*` constants are used by the pre-decoding verifier (see
// below); redundant per-instruction `FUNCT7_*` aliases that duplicated
// `FUNCT7_ADD` or `FUNCT7_MUL` have been removed from `constants.zkc`. See
// `predecode_test.go` for `decodeRTypeSemantic` coverage.
//
// # rd=x0 → NO_OP
//
// When `rd == x0`, architecturally inert I/R/U instructions emit
// `NO_OP` (0) as the record's `compute_op`. At runtime the interpreter
// only advances `pc` by 4 — the same path used for `FENCE` / `FENCE.I`.
//
// Examples mapped to `NO_OP`:
//
//   - `addi x0, t0, 1`, `add x0, t0, t1` (result discarded into x0)
//   - `ld x0, …` (load to x0 — no register writeback, no memory read at runtime)
//   - `lui x0, imm`, `auipc x0, imm`
//   - `addi x0, x0, 0`, `add x0, x0, x0` (strict no-ops)
//
// Not mapped to `NO_OP` (keep semantic `compute_op`):
//
//   - `jal` / `jalr x0, …` — control flow
//   - branches and stores — side effects
//   - `ecall` / `ebreak` — syscalls
//   - any Custom-1 precompile (`KECCAK`, `POSEIDON2`) — memory side effects
//
// This folding lives in `checkNoOp` in `predecode.go` (see `predecode_test.go`).
//
// # Proof boundary
//
// This package computes interpreter inputs; it does not prove that they match
// the raw ELF. TraceR5InterpreterInputs, TraceVerificationKey, and
// TraceVerificationKeyFor build the trace of those inputs without executing the
// program, and likewise do not prove that the inputs match the ELF. The optional
// blobs_executable input is for the
// separate ZkC proof. WithIncludeExecutable and WithSectionsWriter affect
// PrepareInputs; Predecode itself returns only instruction_base and decoded.
package predecoding

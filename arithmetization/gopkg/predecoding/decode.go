package predecoding

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"sort"

	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
)

const (
	// DefaultMaxDecodedRecords is the default cap on the number of records
	// emitted by [Predecode]. The decoded table is dense: it holds one record
	// for every four-byte word between the lowest and the highest executable
	// address, gaps included. The cap turns an implausibly large span, typically
	// executable sections placed far apart, into an error instead of a
	// multi-gigabyte allocation and minutes of decoding: the 32-bit address
	// space allows about 2^30 records, which at roughly half a microsecond per
	// record would take several minutes and about 16 GiB.
	//
	// 16,000,000 records cover 64 MB of executable span and produce about
	// 174 MB of decoded rows. For comparison, the l2_execution guest has
	// 337,394 records (November 2026) and decodes in about 150 ms. Override the
	// cap with [WithMaxDecodedRecords].
	DefaultMaxDecodedRecords uint64 = 16_000_000
	// BitsPerRowOfModuleDecoded determines the number of bits for a single row of the
	// module "decoded" in the RISC-V interpreter.
	BitsPerRowOfModuleDecoded uint = 87
	// InstructionBaseInput contains the lowest aligned executable address.
	InstructionBaseInput = "instruction_base"
	// DecodedInput contains the densely packed predecoded instruction rows.
	DecodedInput = "decoded"
)

const (
	undefinedType = 0
	rType         = 1
	iType         = 2
	sType         = 3
	bType         = 4
	uType         = 5
	jType         = 6
	// miscMemType is the type of the MISC-MEM opcode, which holds FENCE and
	// FENCE.I. Both are no-ops on this VM, so every word with this opcode
	// decodes to NO_OP, whatever its other fields.
	miscMemType = 7
)

// RISC-V opcodes (low 7 bits), mirroring the Opcode constants in constants.zkc.
const (
	opcodeOP      = 0b0110011
	opcodeOP32    = 0b0111011
	opcodeLOAD    = 0b0000011
	opcodeOPIMM   = 0b0010011
	opcodeOPIMM32 = 0b0011011
	opcodeJALR    = 0b1100111
	opcodeSYSTEM  = 0b1110011
	opcodeMISCMEM = 0b0001111
	opcodeSTORE   = 0b0100011
	opcodeBRANCH  = 0b1100011
	opcodeLUI     = 0b0110111
	opcodeAUIPC   = 0b0010111
	opcodeJAL     = 0b1101111
	opcodeCUSTOM1 = 0b0101011
)

// instructionTypeFromOpcode mirrors instruction_type_from_opcode in
// constants.zkc.
func instructionTypeFromOpcode(opcode uint32) uint32 {
	switch opcode {
	case opcodeOP, opcodeOP32, opcodeCUSTOM1:
		return rType
	case opcodeLOAD, opcodeOPIMM, opcodeOPIMM32, opcodeJALR, opcodeSYSTEM:
		return iType
	case opcodeSTORE:
		return sType
	case opcodeBRANCH:
		return bType
	case opcodeLUI, opcodeAUIPC:
		return uType
	case opcodeJAL:
		return jType
	case opcodeMISCMEM:
		return miscMemType
	default:
		return undefinedType
	}
}

// checkNoOp folds the destination register into the already-unified compute op.
// rd is the only field that changes the op after format decoding:
//
//   - rd != x0: the two link ops gain their writeback variant
//     (JALR -> JALR_WB, JAL -> JAL_WB). Every other writeback op is already
//     stored as its *_WB value, so it is returned unchanged.
//   - rd == x0: architecturally inert writeback ops (loads, ALU imm/reg,
//     LUI/AUIPC) collapse to NO_OP, since their only effect is writing
//     registers[rd] and x0 is hardwired to zero. Control-flow, memory, syscall,
//     and precompile ops keep their semantic op, and COMPUTE_INVALID stays
//     invalid.
func checkNoOp(instrType, op, rd uint32) uint32 {
	if rd != 0 {
		switch op {
		case itypeJalr:
			return itypeJalrWB
		case jtypeJal:
			return jtypeJalWB
		}
		return op
	}

	// rd == x0: collapse inert writeback ops to NO_OP.
	switch instrType {
	case miscMemType:
		return computeNoOp
	case iType:
		switch op {
		case computeInvalid, itypeJalr, itypeEcall, itypeEbreak:
			return op
		default:
			return computeNoOp
		}
	case rType:
		switch op {
		case computeInvalid, rtypeOpKeccak, rtypeOpPoseidon2:
			return op
		default:
			return computeNoOp
		}
	case uType:
		if op == computeInvalid {
			return op
		}
		return computeNoOp
	default: // sType, bType, jType, undefined
		return op
	}
}

// I-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc. WB means Write Back, when the result is written back
// to the register file.
const (
	itypeRead8SgnWB   = 1  // LB, read signed 8 bits, sign extend to 64 bits
	itypeRead16SgnWB  = 2  // LH
	itypeRead32SgnWB  = 3  // LW
	itypeRead64WB     = 4  // LD
	itypeRead8ZextWB  = 5  // LBU, read unsigned 8 bits, zero extend to 64 bits
	itypeRead16ZextWB = 6  // LHU
	itypeRead32ZextWB = 7  // LWU
	itypeOpAddiWB     = 8  // ADDI
	itypeOpSltiWB     = 9  // SLTI
	itypeOpSltiuWB    = 10 // SLTIU
	itypeOpXoriWB     = 11 // XORI
	itypeOpOriWB      = 12 // ORI
	itypeOpAndiWB     = 13 // ANDI
	itypeOpSlliWB     = 14 // SLLI
	itypeOpSrliWB     = 15 // SRLI
	itypeOpSraiWB     = 16 // SRAI
	itypeOpAddiwWB    = 17 // ADDIW
	itypeOpSlliwWB    = 18 // SLLIW
	itypeOpSrliwWB    = 19 // SRLIW
	itypeOpSraiwWB    = 20 // SRAIW
	itypeJalr         = 21 // JALR
	itypeJalrWB       = 22 // JALR_WB
	itypeEcall        = 23 // ECALL
	itypeEbreak       = 24 // EBREAK
)

// R-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc.
const (
	rtypeOpAddWB     = 25 // ADD
	rtypeOpSubWB     = 26 // SUB
	rtypeOpSllWB     = 27 // SLL
	rtypeOpSltWB     = 28 // SLT
	rtypeOpSltuWB    = 29 // SLTU
	rtypeOpXorWB     = 30 // XOR
	rtypeOpSrlWB     = 31 // SRL
	rtypeOpSraWB     = 32 // SRA
	rtypeOpOrWB      = 33 // OR
	rtypeOpAndWB     = 34 // AND
	rtypeOpMulWB     = 35 // MUL
	rtypeOpMulhWB    = 36 // MULH
	rtypeOpMulhsuWB  = 37 // MULHSU
	rtypeOpMulhuWB   = 38 // MULHU
	rtypeOpDivWB     = 39 // DIV
	rtypeOpDivuWB    = 40 // DIVU
	rtypeOpRemWB     = 41 // REM
	rtypeOpRemuWB    = 42 // REMU
	rtypeOpAddwWB    = 43 // ADDW
	rtypeOpSubwWB    = 44 // SUBW
	rtypeOpSllwWB    = 45 // SLLW
	rtypeOpSrlwWB    = 46 // SRLW
	rtypeOpSrawWB    = 47 // SRAW
	rtypeOpMulwWB    = 48 // MULW
	rtypeOpDivwWB    = 49 // DIVW
	rtypeOpDivuwWB   = 50 // DIVUW
	rtypeOpRemwWB    = 51 // REMW
	rtypeOpRemuwWB   = 52 // REMUW
	rtypeOpKeccak    = 53 // KECCAK
	rtypeOpPoseidon2 = 54 // POSEIDON2
)

// S-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc.
const (
	stypeStore8  = 56 // SB
	stypeStore16 = 57 // SH
	stypeStore32 = 58 // SW
	stypeStore64 = 59 // SD
)

// B-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc. COMPUTE_INVALID marks non-B slots and unrecognised
// funct3 values.
const (
	btypeBeq  = 60 // BEQ  (funct3 0b000)
	btypeBne  = 61 // BNE  (funct3 0b001)
	btypeBlt  = 62 // BLT  (funct3 0b100)
	btypeBge  = 63 // BGE  (funct3 0b101)
	btypeBltu = 64 // BLTU (funct3 0b110)
	btypeBgeu = 65 // BGEU (funct3 0b111)
)

// J-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc.
const (
	jtypeJal   = 66 // JAL
	jtypeJalWB = 67 // JAL_WB
)

// U-type semantic compute_op values. These are the unified ComputeOp codes and
// MUST match constants.zkc.
const (
	utypeLuiWB   = 68 // LUI
	utypeAuipcWB = 69 // AUIPC
)

const (
	funct12Ecall  = 0b000000000000
	funct12Ebreak = 0b000000000001
)

// Unified compute_op sentinels. These MUST match the ComputeOp constants in
// arithmetization/src/main/common/constants.zkc. All semantic ops are assigned
// their unified ComputeOp value directly in the per-format const blocks above,
// so the decoders already return unified codes.
const (
	computeNoOp    = 0
	computeInvalid = 255
)

// imm12Funct6 extracts the funct6 field (imm12[11:6]) that validates RV64
// immediate shifts (slli/srli/srai).
func imm12Funct6(imm12 uint32) uint32 { return (imm12 >> 6) & 0x3f }

// imm12Funct7 extracts the funct7 field (imm12[11:5]) that validates RV64 word
// immediate shifts (slliw/srliw/sraiw).
func imm12Funct7(imm12 uint32) uint32 { return (imm12 >> 5) & 0x7f }

// imm12Uimm6 extracts the 6-bit shift amount (imm12[5:0]) for RV64 shifts.
func imm12Uimm6(imm12 uint32) uint32 { return imm12 & 0x3f }

// imm12Uimm5 extracts the 5-bit shift amount (imm12[4:0]) for RV64 word shifts.
func imm12Uimm5(imm12 uint32) uint32 { return imm12 & 0x1f }

// decodeITypeSemantic maps a raw I-type encoding to a unified compute op and normalized immediate.
// Shift amounts are stripped to their low uimm6/uimm5 bits; funct6/funct7
// validation happens here.
func decodeITypeSemantic(opcode, funct3, imm12 uint32) (computeOp, normalizedImm12 uint32) {
	funct6 := imm12Funct6(imm12)
	funct7FromImm := imm12Funct7(imm12)
	uimm6 := imm12Uimm6(imm12)
	uimm5 := imm12Uimm5(imm12)

	switch opcode {
	case opcodeLOAD:
		switch funct3 {
		case 0b000:
			return itypeRead8SgnWB, imm12 // LB, read signed 8 bits, sign extend to 64 bits
		case 0b001:
			return itypeRead16SgnWB, imm12 // LH, read signed 16 bits, sign extend to 64 bits
		case 0b010:
			return itypeRead32SgnWB, imm12 // LW, read signed 32 bits, sign extend to 64 bits
		case 0b011:
			return itypeRead64WB, imm12 // LD, read 64 bits
		case 0b100:
			return itypeRead8ZextWB, imm12 // LBU, read unsigned 8 bits, zero extend to 64 bits
		case 0b101:
			return itypeRead16ZextWB, imm12 // LHU, read unsigned 16 bits, zero extend to 64 bits
		case 0b110:
			return itypeRead32ZextWB, imm12 // LWU, read unsigned 32 bits, zero extend to 64 bits
		default:
			return computeInvalid, imm12
		}
	case opcodeOPIMM:
		switch funct3 {
		case 0b000:
			return itypeOpAddiWB, imm12 // ADDI, rd = rs1 + imm
		case 0b010:
			return itypeOpSltiWB, imm12 // SLTI, rd = 1 if rs1 < imm (signed), else 0
		case 0b011:
			return itypeOpSltiuWB, imm12 // SLTIU, rd = 1 if rs1 < imm (unsigned), else 0
		case 0b100:
			return itypeOpXoriWB, imm12 // XORI, rd = rs1 ^ imm
		case 0b110:
			return itypeOpOriWB, imm12 // ORI, rd = rs1 | imm
		case 0b111:
			return itypeOpAndiWB, imm12 // ANDI, rd = rs1 & imm
		case 0b001:
			if funct6 != 0b000000 {
				return computeInvalid, imm12
			}
			return itypeOpSlliWB, uimm6 // SLLI, rd = rs1 << shamt, 6-bit shamt
		case 0b101:
			switch funct6 {
			case 0b000000:
				return itypeOpSrliWB, uimm6 // SRLI, rd = rs1 >> shamt (logical), 6-bit shamt
			case 0b010000:
				return itypeOpSraiWB, uimm6 // SRAI, rd = rs1 >> shamt (arithmetic), 6-bit shamt
			default:
				return computeInvalid, imm12
			}
		default:
			return computeInvalid, imm12
		}
	case opcodeOPIMM32:
		switch funct3 {
		case 0b000:
			return itypeOpAddiwWB, imm12 // ADDIW, 32-bit rs1 + imm, sign extend to 64 bits
		case 0b001:
			if funct7FromImm != 0b0000000 {
				return computeInvalid, imm12
			}
			return itypeOpSlliwWB, uimm5 // SLLIW, 32-bit rs1 << shamt, 5-bit shamt, sign extend to 64 bits
		case 0b101:
			switch funct7FromImm {
			case 0b0000000:
				return itypeOpSrliwWB, uimm5 // SRLIW, 32-bit rs1 >> shamt (logical), sign extend to 64 bits
			case 0b0100000:
				return itypeOpSraiwWB, uimm5 // SRAIW, 32-bit rs1 >> shamt (arithmetic), sign extend to 64 bits
			default:
				return computeInvalid, imm12
			}
		default:
			return computeInvalid, imm12
		}
	case opcodeJALR:
		if funct3 != 0b000 {
			return computeInvalid, imm12
		}
		return itypeJalr, imm12 // JALR, jump to rs1 + imm; checkNoOp adds the link to rd
	case opcodeSYSTEM:
		switch funct3 {
		case 0b000:
			switch imm12 {
			case funct12Ecall:
				return itypeEcall, imm12 // ECALL, system call
			case funct12Ebreak:
				return itypeEbreak, imm12 // EBREAK, breakpoint
			default:
				return computeInvalid, imm12
			}
		default:
			return computeInvalid, imm12
		}
	default:
		return computeInvalid, imm12
	}
}

// decodeRTypeSemantic maps a raw R-type encoding to a unified compute op.
func decodeRTypeSemantic(opcode, funct3, funct7 uint32) (computeOp uint32) {
	switch opcode {
	case opcodeOP:
		switch funct7 {
		case 0b0000001:
			switch funct3 {
			case 0b000:
				return rtypeOpMulWB // MUL, rd = low 64 bits of rs1 * rs2
			case 0b001:
				return rtypeOpMulhWB // MULH, rd = high 64 bits of rs1 * rs2 (signed * signed)
			case 0b010:
				return rtypeOpMulhsuWB // MULHSU, rd = high 64 bits of rs1 * rs2 (signed * unsigned)
			case 0b011:
				return rtypeOpMulhuWB // MULHU, rd = high 64 bits of rs1 * rs2 (unsigned * unsigned)
			case 0b100:
				return rtypeOpDivWB // DIV, rd = rs1 / rs2 (signed)
			case 0b101:
				return rtypeOpDivuWB // DIVU, rd = rs1 / rs2 (unsigned)
			case 0b110:
				return rtypeOpRemWB // REM, rd = rs1 % rs2 (signed)
			case 0b111:
				return rtypeOpRemuWB // REMU, rd = rs1 % rs2 (unsigned)
			}
		case 0b0000000:
			switch funct3 {
			case 0b000:
				return rtypeOpAddWB // ADD, rd = rs1 + rs2
			case 0b001:
				return rtypeOpSllWB // SLL, rd = rs1 << rs2[5:0]
			case 0b010:
				return rtypeOpSltWB // SLT, rd = 1 if rs1 < rs2 (signed), else 0
			case 0b011:
				return rtypeOpSltuWB // SLTU, rd = 1 if rs1 < rs2 (unsigned), else 0
			case 0b100:
				return rtypeOpXorWB // XOR, rd = rs1 ^ rs2
			case 0b101:
				return rtypeOpSrlWB // SRL, rd = rs1 >> rs2[5:0] (logical)
			case 0b110:
				return rtypeOpOrWB // OR, rd = rs1 | rs2
			case 0b111:
				return rtypeOpAndWB // AND, rd = rs1 & rs2
			}
		case 0b0100000:
			switch funct3 {
			case 0b000:
				return rtypeOpSubWB // SUB, rd = rs1 - rs2
			case 0b101:
				return rtypeOpSraWB // SRA, rd = rs1 >> rs2[5:0] (arithmetic)
			}
		}
		return computeInvalid
	case opcodeOP32:
		switch funct7 {
		case 0b0000001:
			switch funct3 {
			case 0b000:
				return rtypeOpMulwWB // MULW, 32-bit rs1 * rs2, sign extend to 64 bits
			case 0b100:
				return rtypeOpDivwWB // DIVW, 32-bit rs1 / rs2 (signed), sign extend to 64 bits
			case 0b101:
				return rtypeOpDivuwWB // DIVUW, 32-bit rs1 / rs2 (unsigned), sign extend to 64 bits
			case 0b110:
				return rtypeOpRemwWB // REMW, 32-bit rs1 % rs2 (signed), sign extend to 64 bits
			case 0b111:
				return rtypeOpRemuwWB // REMUW, 32-bit rs1 % rs2 (unsigned), sign extend to 64 bits
			}
		case 0b0000000:
			switch funct3 {
			case 0b000:
				return rtypeOpAddwWB // ADDW, 32-bit rs1 + rs2, sign extend to 64 bits
			case 0b001:
				return rtypeOpSllwWB // SLLW, 32-bit rs1 << rs2[4:0], sign extend to 64 bits
			case 0b101:
				return rtypeOpSrlwWB // SRLW, 32-bit rs1 >> rs2[4:0] (logical), sign extend to 64 bits
			}
		case 0b0100000:
			switch funct3 {
			case 0b000:
				return rtypeOpSubwWB // SUBW, 32-bit rs1 - rs2, sign extend to 64 bits
			case 0b101:
				return rtypeOpSrawWB // SRAW, 32-bit rs1 >> rs2[4:0] (arithmetic), sign extend to 64 bits
			}
		}
		return computeInvalid
	case opcodeCUSTOM1:
		if funct7 != 0b0000000 {
			return computeInvalid
		}
		switch funct3 {
		case 0b000:
			return rtypeOpKeccak // KECCAK precompile, not a standard RISC-V instruction
		case 0b001:
			return rtypeOpPoseidon2 // POSEIDON2 precompile, not a standard RISC-V instruction
		default:
			return computeInvalid
		}
	default:
		return computeInvalid
	}
}

// decodeSTypeSemantic maps a raw S-type funct3 to a semantic store compute op.
func decodeSTypeSemantic(funct3 uint32) (computeOp uint32) {
	switch funct3 {
	case 0b000:
		return stypeStore8 // SB, store the low 8 bits of rs2 at rs1 + imm
	case 0b001:
		return stypeStore16 // SH, store the low 16 bits of rs2 at rs1 + imm
	case 0b010:
		return stypeStore32 // SW, store the low 32 bits of rs2 at rs1 + imm
	case 0b011:
		return stypeStore64 // SD, store the 64 bits of rs2 at rs1 + imm
	default:
		return computeInvalid
	}
}

// decodeBTypeSemantic maps a branch funct3 to its unified compute op, or to
// COMPUTE_INVALID when the funct3 is not a branch.
func decodeBTypeSemantic(funct3 uint32) uint32 {
	switch funct3 {
	case 0b000:
		return btypeBeq // BEQ, branch to pc + imm if rs1 == rs2
	case 0b001:
		return btypeBne // BNE, branch to pc + imm if rs1 != rs2
	case 0b100:
		return btypeBlt // BLT, branch to pc + imm if rs1 < rs2 (signed)
	case 0b101:
		return btypeBge // BGE, branch to pc + imm if rs1 >= rs2 (signed)
	case 0b110:
		return btypeBltu // BLTU, branch to pc + imm if rs1 < rs2 (unsigned)
	case 0b111:
		return btypeBgeu // BGEU, branch to pc + imm if rs1 >= rs2 (unsigned)
	default:
		return computeInvalid
	}
}

// decodeJTypeSemantic maps a raw J-type encoding to a semantic base compute op.
func decodeJTypeSemantic(opcode uint32) (computeOp uint32) {
	if opcode == opcodeJAL {
		return jtypeJal // JAL, jump to pc + imm; checkNoOp adds the link to rd
	}
	return computeInvalid
}

// assembleJTypeImm reassembles the split J-type immediate and sign-extends it
// to the 64-bit imm.
func assembleJTypeImm(instr uint32) uint64 {
	imm20 := (instr >> 31) & 0x1
	imm10_1 := (instr >> 21) & 0x3ff
	imm11 := (instr >> 20) & 0x1
	imm19_12 := (instr >> 12) & 0xff
	imm21 := uint32((imm20 << 20) | (imm19_12 << 12) | (imm11 << 11) | (imm10_1 << 1))
	return uint64(signExtend21(imm21))
}

func signExtend21(x uint32) int64 {
	x &= 0x1fffff
	return int64(int32(x<<11) >> 11)
}

// assembleBTypeImm reassembles the split B-type immediate and sign-extends it
// to the 64-bit imm.
func assembleBTypeImm(instr uint32) uint64 {
	immSign := (instr >> 31) & 0x1
	imm10_5 := (instr >> 25) & 0x3f
	imm4_1 := (instr >> 8) & 0xf
	imm11 := (instr >> 7) & 0x1
	imm13 := uint32((immSign << 12) | (imm11 << 11) | (imm10_5 << 5) | (imm4_1 << 1))
	return uint64(signExtend13(imm13))
}

func signExtend13(x uint32) int64 {
	x &= 0x1fff
	return int64(int32(x<<19) >> 19)
}

// assembleUTypeImm places the U-type upper immediate imm[31:12] into bits
// [31:12] and sign-extends bit 31 to the 64-bit imm.
func assembleUTypeImm(instr uint32) uint64 {
	imm20 := (instr >> 12) & 0xfffff
	word := uint32(imm20 << 12)
	return uint64(int64(int32(word)))
}

// assembleSTypeImm reassembles the split S-type store offset, imm[11:5] from
// instruction bits [31:25] and imm[4:0] from bits [11:7], and sign-extends it
// to the 64-bit imm.
func assembleSTypeImm(instr uint32) uint64 {
	simm12 := (((instr >> 31) & 1) << 11) |
		(((instr >> 25) & 0x3f) << 5) |
		((instr >> 7) & 0x1f)
	return uint64(signExtend12(simm12))
}

func signExtend12(x uint32) int64 {
	x &= 0xfff
	return int64(int32(x<<20) >> 20)
}

// assembleITypeImm sign-extends the normalized 12-bit I-type immediate to the
// 64-bit imm.
func assembleITypeImm(normImm12 uint32) uint64 {
	return uint64(signExtend12(normImm12))
}

// decodeUTypeSemantic maps a raw U-type opcode to a unified compute op.
func decodeUTypeSemantic(opcode uint32) (computeOp uint32) {
	switch opcode {
	case opcodeLUI:
		return utypeLuiWB // LUI, rd = imm (upper 20 bits, low 12 bits zero)
	case opcodeAUIPC:
		return utypeAuipcWB // AUIPC, rd = pc + imm (upper 20 bits, low 12 bits zero)
	default:
		return computeInvalid
	}
}

// unifiedOperands builds the four operand fields of one decoded row.
// The immediate comes from the assemble function for that instruction type.
// Registers the format does not use are zero.
// Misc-mem and undefined types write zeros as they don't use operands.
func unifiedOperands(instrType uint32, instruction, opcode, imm12, funct3, rs1, rs2, rd uint32) (imm, opRs1, opRs2, opRd uint64) {
	switch instrType {
	case iType:
		_, normImm12 := decodeITypeSemantic(opcode, funct3, imm12)
		return assembleITypeImm(normImm12), uint64(rs1), 0, uint64(rd)
	case rType:
		return 0, uint64(rs1), uint64(rs2), uint64(rd)
	case sType:
		return assembleSTypeImm(instruction), uint64(rs1), uint64(rs2), 0
	case bType:
		return assembleBTypeImm(instruction), uint64(rs1), uint64(rs2), 0
	case jType:
		return assembleJTypeImm(instruction), 0, 0, uint64(rd)
	case uType:
		return assembleUTypeImm(instruction), 0, 0, uint64(rd)
	default:
		// Misc-mem and undefined types don't use operands.
		return 0, 0, 0, 0
	}
}

type bitWriter struct {
	buf   []byte
	nbits int
}

// writeBits appends the low `width` bits of `val`, most-significant bit first.
func (w *bitWriter) writeBits(val uint64, width int) {
	for i := width - 1; i >= 0; i-- {
		if w.nbits%8 == 0 {
			w.buf = append(w.buf, 0)
		}
		if (val>>uint(i))&1 == 1 {
			w.buf[w.nbits/8] |= 1 << uint(7-(w.nbits%8))
		}
		w.nbits++
	}
}

type config struct {
	maxDecodedRecords uint64
	// maxDecodedRecordsSet is true when WithMaxDecodedRecords was given. Zero
	// is a valid cap, so the value alone cannot tell.
	maxDecodedRecordsSet bool
	includeExecutable    bool
	sectionsWriter       io.Writer
}

// Option configures predecoding.
type Option func(*config) error

// WithMaxDecodedRecords limits the aligned executable span decoded by
// [Predecode] and [PrepareInputs]. A zero limit rejects every non-empty
// executable program.
func WithMaxDecodedRecords(maximum uint64) Option {
	return func(cfg *config) error {
		cfg.maxDecodedRecords = maximum
		cfg.maxDecodedRecordsSet = true
		return nil
	}
}

// WithIncludeExecutable includes the executable-blob bitmap used by the
// standalone predecoding proof in the map returned by [PrepareInputs].
func WithIncludeExecutable() Option {
	return func(cfg *config) error {
		cfg.includeExecutable = true
		return nil
	}
}

// WithSectionsWriter writes the legacy diagnostic blob table while
// [PrepareInputs] encodes the ELF mapping.
func WithSectionsWriter(writer io.Writer) Option {
	return func(cfg *config) error {
		if writer == nil {
			return fmt.Errorf("sections writer is nil")
		}
		cfg.sectionsWriter = writer
		return nil
	}
}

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

// DecodedProgram is the cached predecoded contribution to the R5 inputs.
type DecodedProgram struct {
	InstructionBase uint64
	Decoded         []byte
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

// Predecode creates one packed instruction row for every four-byte word in the
// aligned span containing the program's executable blobs.
func Predecode(program Program, options ...Option) (DecodedProgram, error) {
	cfg, err := applyOptions(options)
	if err != nil {
		return DecodedProgram{}, err
	}
	return predecode(program, cfg.maxDecodedRecords)
}

func applyOptions(options []Option) (config, error) {
	cfg := config{maxDecodedRecords: DefaultMaxDecodedRecords}
	for _, option := range options {
		if option == nil {
			return config{}, fmt.Errorf("applying predecoding option: nil option")
		}
		if err := option(&cfg); err != nil {
			return config{}, fmt.Errorf("applying predecoding option: %w", err)
		}
	}
	return cfg, nil
}

func predecode(program Program, maxDecodedRecords uint64) (DecodedProgram, error) {
	base, image, records, err := executableImage(program.Blobs, maxDecodedRecords)
	if err != nil {
		return DecodedProgram{}, err
	}
	decoded := decodeImage(image, records)
	return DecodedProgram{InstructionBase: base, Decoded: decoded}, nil
}

// executableBlobs keeps the executable blobs and sorts them by address.
func executableBlobs(blobs []Blob) ([]Blob, error) {
	executable := make([]Blob, 0, len(blobs))
	for _, blob := range blobs {
		if blob.Executable {
			executable = append(executable, blob)
		}
	}
	if len(executable) == 0 {
		return nil, fmt.Errorf("no executable blobs found for instruction decoding")
	}
	sort.SliceStable(executable, func(i, j int) bool {
		return executable[i].Address < executable[j].Address
	})
	return executable, nil
}

// executableSpanEnd returns the highest end address of the blobs.
// The blobs are in address order. A blob whose end wraps the address space,
// or a non-empty blob that overlaps the previous one, is rejected. An empty
// blob does not move the previous end. The end must fit in a 32-bit address
// with room to round it up to a multiple of 4.
func executableSpanEnd(blobs []Blob) (uint64, error) {
	var previousEnd, maxEnd uint64
	for i, blob := range blobs {
		end := blob.Address + uint64(len(blob.Data))
		if end < blob.Address {
			return 0, fmt.Errorf(
				"executable blob at %#x overflows address space",
				blob.Address,
			)
		}
		if i != 0 && len(blob.Data) != 0 && blob.Address < previousEnd {
			return 0, fmt.Errorf(
				"executable blob at %#x overlaps preceding blob ending at %#x",
				blob.Address,
				previousEnd,
			)
		}
		if len(blob.Data) != 0 {
			previousEnd = end
		}
		if end > maxEnd {
			maxEnd = end
		}
	}
	if maxEnd > math.MaxUint32-3 {
		return 0, fmt.Errorf("executable span end %#x is outside the 32-bit address space", maxEnd)
	}
	return maxEnd, nil
}

// executableSpan rounds the blob range to 4-byte words. base is the first
// address rounded down, and records is the number of words up to maxEnd
// rounded up. The count must fit maxRecords and a Go slice.
func executableSpan(firstAddress, maxEnd, maxRecords uint64) (base, records uint64, err error) {
	base = firstAddress &^ uint64(3)
	alignedEnd := (maxEnd + 3) &^ uint64(3)
	records = (alignedEnd - base) / 4
	if records > maxRecords {
		return 0, 0, fmt.Errorf(
			"decoded program would have %d records (cap %d); executable span [%#x, %#x) is likely non-contiguous; "+
				"override the cap with WithMaxDecodedRecords, or with ELF2JSON_MAX_DECODED_RECORDS for elf_to_json",
			records,
			maxRecords,
			base,
			alignedEnd,
		)
	}
	span := alignedEnd - base
	if span > uint64(math.MaxInt) {
		return 0, 0, fmt.Errorf("executable span has unsupported size %d", span)
	}
	return base, records, nil
}

func executableImage(
	blobs []Blob,
	maxRecords uint64,
) (uint64, []byte, uint64, error) {
	executable, err := executableBlobs(blobs)
	if err != nil {
		return 0, nil, 0, err
	}
	maxEnd, err := executableSpanEnd(executable)
	if err != nil {
		return 0, nil, 0, err
	}
	base, records, err := executableSpan(executable[0].Address, maxEnd, maxRecords)
	if err != nil {
		return 0, nil, 0, err
	}
	image := make([]byte, int(records*4))
	for _, blob := range executable {
		copy(image[blob.Address-base:], blob.Data)
	}
	return base, image, records, nil
}

// decodeImage reads records consecutive little-endian instruction words from
// image, one every four bytes, and appends one decoded row per word.
func decodeImage(image []byte, records uint64) []byte {
	var decoded bitWriter
	for record := range records {
		offset := record * 4
		instruction := binary.LittleEndian.Uint32(image[offset : offset+4])
		decodeInstruction(&decoded, instruction)
	}
	return decoded.buf
}

// instructionFields holds the raw RISC-V fields sliced out of a 32-bit
// instruction word.
type instructionFields struct {
	opcode uint32
	rd     uint32
	funct3 uint32
	rs1    uint32
	rs2    uint32
	imm12  uint32
	funct7 uint32
}

// extractFields slices the standard RISC-V fields out of a raw instruction word.
// Each field is shifted down to bit 0 and masked to its width;
//
//	bit: 31       25 24    20 19    15 14   12 11    7 6         0
//	    [  funct7  ][  rs2  ][  rs1  ][funct3][  rd  ][  opcode  ]  R-type view
//	    [         imm12     ][  rs1  ][funct3][  rd  ][ opcode   ]  I-type view
func extractFields(instruction uint32) instructionFields {
	return instructionFields{
		opcode: instruction & 0x7f,
		rd:     (instruction >> 7) & 0x1f,
		funct3: (instruction >> 12) & 0x7,
		rs1:    (instruction >> 15) & 0x1f,
		rs2:    (instruction >> 20) & 0x1f,
		imm12:  (instruction >> 20) & 0xfff,
		funct7: (instruction >> 25) & 0x7f,
	}
}

// decodeInstruction writes the predecoded instruction to the bitWriter.
// 87 bits :
// - 8 bits: compute op
// - 64 bits: immediate
// - 5 bits: operand RS1
// - 5 bits: operand RS2
// - 5 bits: operand RD
func decodeInstruction(decoded *bitWriter, instruction uint32) {

	// Extract the fields from the instruction.
	fields := extractFields(instruction)
	opcode := fields.opcode
	rd := fields.rd
	funct3 := fields.funct3
	rs1 := fields.rs1
	rs2 := fields.rs2
	imm12 := fields.imm12
	funct7 := fields.funct7

	// Classify the instruction and get the compute op.
	instructionType := instructionTypeFromOpcode(opcode)
	computeOp := classifyInstruction(instructionType, opcode, funct3, funct7, imm12, rd)

	// Get the operands depending on the instruction type.
	imm, operandRS1, operandRS2, operandRD := unifiedOperands(
		instructionType,
		instruction,
		opcode,
		imm12,
		funct3,
		rs1,
		rs2,
		rd,
	)

	// Write to the bitWriter
	decoded.writeBits(uint64(computeOp), 8)
	decoded.writeBits(imm, 64)
	decoded.writeBits(operandRS1, 5)
	decoded.writeBits(operandRS2, 5)
	decoded.writeBits(operandRD, 5)
}

func classifyInstruction(instructionType, opcode, funct3, funct7, imm12, rd uint32) uint32 {
	var op uint32
	switch instructionType {
	case miscMemType:
		op = computeNoOp
	case iType:
		op, _ = decodeITypeSemantic(opcode, funct3, imm12)
	case rType:
		op = decodeRTypeSemantic(opcode, funct3, funct7)
	case sType:
		op = decodeSTypeSemantic(funct3)
	case bType:
		op = decodeBTypeSemantic(funct3)
	case jType:
		op = decodeJTypeSemantic(opcode)
	case uType:
		op = decodeUTypeSemantic(opcode)
	default:
		// undefinedType, and any type this switch does not handle.
		op = computeInvalid
	}
	return checkNoOp(instructionType, op, rd)
}

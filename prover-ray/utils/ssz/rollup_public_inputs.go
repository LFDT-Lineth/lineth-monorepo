package ssz

import (
	"encoding/binary"
	"fmt"
)

// This file encodes the public inputs of a rollup proof, the SSZ that the
// rollup guest outputs after its schema id (0x0005) and that the aggregation
// guest reads, as rollup_spec/rollup_ssz.py::_ssz_rollup_public_input
// (riscv-guests guest_common core_serde/rollup_proof.zig::RollupPublicInput).

// RollupPublicInputs are the public inputs of one rollup proof.
type RollupPublicInputs struct {
	EndBlockNumber                        uint64
	EndBlockTimestamp                     uint64
	EndL1L2BridgeRollingHash              [32]byte
	EndL1L2BridgeRollingHashMessageNumber uint64
	DynamicChainConfigHash                [32]byte
	ParentFtxRollingHash                  [32]byte
	ParentFtxNumber                       uint64
	EndFtxRollingHash                     [32]byte
	EndProcessedFtxNumber                 uint64
	ParentDataRollingHash                 [32]byte
	EndDataRollingHash                    [32]byte
	ParentBlockHash                       [32]byte
	EndBlockHash                          [32]byte
	ParentSharedBlobCarryOverTailBytes    uint64
	FinalSharedBlobCarryOverTailBytes     uint64
	L2L1Messages                          [][32]byte
	FilteredAddresses                     [][20]byte
	ProgramVKs                            [][32]byte
	BlockCount                            uint64
	L2MessagingBlocksOffsets              []uint16
}

// EncodeRollupPublicInputs encodes pi as SSZ(RollupPublicInput), without the
// schema id. Bounds on the list lengths are the guest's to check.
func EncodeRollupPublicInputs(pi RollupPublicInputs) ([]byte, error) {
	offsets := make([]byte, 2*len(pi.L2MessagingBlocksOffsets))
	for i, o := range pi.L2MessagingBlocksOffsets {
		binary.LittleEndian.PutUint16(offsets[2*i:], o)
	}
	body, err := sszContainer(
		fixed(sszUint64(pi.EndBlockNumber)),
		fixed(sszUint64(pi.EndBlockTimestamp)),
		fixed(pi.EndL1L2BridgeRollingHash[:]),
		fixed(sszUint64(pi.EndL1L2BridgeRollingHashMessageNumber)),
		fixed(pi.DynamicChainConfigHash[:]),
		fixed(pi.ParentFtxRollingHash[:]),
		fixed(sszUint64(pi.ParentFtxNumber)),
		fixed(pi.EndFtxRollingHash[:]),
		fixed(sszUint64(pi.EndProcessedFtxNumber)),
		fixed(pi.ParentDataRollingHash[:]),
		fixed(pi.EndDataRollingHash[:]),
		fixed(pi.ParentBlockHash[:]),
		fixed(pi.EndBlockHash[:]),
		fixed(sszUint64(pi.ParentSharedBlobCarryOverTailBytes)),
		fixed(sszUint64(pi.FinalSharedBlobCarryOverTailBytes)),
		variable(sszListFixed(hashes(pi.L2L1Messages))),
		variable(sszListFixed(addresses(pi.FilteredAddresses))),
		variable(sszListFixed(hashes(pi.ProgramVKs))),
		fixed(sszUint64(pi.BlockCount)),
		variable(offsets),
	)
	if err != nil {
		return nil, fmt.Errorf("rollup public inputs: %w", err)
	}
	return body, nil
}

// hashes returns 32-byte list elements as slices.
func hashes(list [][32]byte) [][]byte {
	out := make([][]byte, len(list))
	for i := range list {
		out[i] = list[i][:]
	}
	return out
}

// addresses returns 20-byte list elements as slices.
func addresses(list [][20]byte) [][]byte {
	out := make([][]byte, len(list))
	for i := range list {
		out[i] = list[i][:]
	}
	return out
}

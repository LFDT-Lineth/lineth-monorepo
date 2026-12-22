package ssz

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rollupPublicInputsVector is testdata/rollup_public_inputs.json, written by
// generate.py with the spec's own encoder: the values, and their SSZ.
type rollupPublicInputsVector struct {
	Values struct {
		EndBlockNumber                        uint64   `json:"end_block_number"`
		EndBlockTimestamp                     uint64   `json:"end_block_timestamp"`
		EndL1L2BridgeRollingHash              string   `json:"end_l1_l2_bridge_rolling_hash"`
		EndL1L2BridgeRollingHashMessageNumber uint64   `json:"end_l1_l2_bridge_rolling_hash_message_number"`
		DynamicChainConfigHash                string   `json:"dynamic_chain_config_hash"`
		ParentFtxRollingHash                  string   `json:"parent_ftx_rolling_hash"`
		ParentFtxNumber                       uint64   `json:"parent_ftx_number"`
		EndFtxRollingHash                     string   `json:"end_ftx_rolling_hash"`
		EndProcessedFtxNumber                 uint64   `json:"end_processed_ftx_number"`
		ParentDataRollingHash                 string   `json:"parent_data_rolling_hash"`
		EndDataRollingHash                    string   `json:"end_data_rolling_hash"`
		ParentBlockHash                       string   `json:"parent_block_hash"`
		EndBlockHash                          string   `json:"end_block_hash"`
		ParentSharedBlobCarryOverTailBytes    uint64   `json:"parent_shared_blob_carry_over_tail_bytes"`
		FinalSharedBlobCarryOverTailBytes     uint64   `json:"final_shared_blob_carry_over_tail_bytes"`
		L2L1Messages                          []string `json:"l2_l1_messages"`
		FilteredAddresses                     []string `json:"filtered_addresses"`
		ProgramVKs                            []string `json:"program_vks"`
		BlockCount                            uint64   `json:"block_count"`
		L2MessagingBlocksOffsets              []uint16 `json:"l2_messaging_blocks_offsets"`
	} `json:"values"`
	SSZ string `json:"ssz"`
}

// The aggregation guest decodes these bytes and checks the rollup proof
// against their hash, so the encoder must match the spec byte for byte: a
// wrong field order or width would make every made-up rollup proof rejected.
func TestEncodeRollupPublicInputsMatchesSpec(t *testing.T) {
	data, err := os.ReadFile("testdata/rollup_public_inputs.json")
	require.NoError(t, err)
	var vec rollupPublicInputsVector
	require.NoError(t, json.Unmarshal(data, &vec))
	v := vec.Values

	h32 := func(s string) [32]byte {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		require.Len(t, b, 32)
		return [32]byte(b)
	}
	list32 := func(ss []string) [][32]byte {
		out := make([][32]byte, len(ss))
		for i, s := range ss {
			out[i] = h32(s)
		}
		return out
	}
	addrs := make([][20]byte, len(v.FilteredAddresses))
	for i, s := range v.FilteredAddresses {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		require.Len(t, b, 20)
		addrs[i] = [20]byte(b)
	}

	got, err := EncodeRollupPublicInputs(RollupPublicInputs{
		EndBlockNumber:                        v.EndBlockNumber,
		EndBlockTimestamp:                     v.EndBlockTimestamp,
		EndL1L2BridgeRollingHash:              h32(v.EndL1L2BridgeRollingHash),
		EndL1L2BridgeRollingHashMessageNumber: v.EndL1L2BridgeRollingHashMessageNumber,
		DynamicChainConfigHash:                h32(v.DynamicChainConfigHash),
		ParentFtxRollingHash:                  h32(v.ParentFtxRollingHash),
		ParentFtxNumber:                       v.ParentFtxNumber,
		EndFtxRollingHash:                     h32(v.EndFtxRollingHash),
		EndProcessedFtxNumber:                 v.EndProcessedFtxNumber,
		ParentDataRollingHash:                 h32(v.ParentDataRollingHash),
		EndDataRollingHash:                    h32(v.EndDataRollingHash),
		ParentBlockHash:                       h32(v.ParentBlockHash),
		EndBlockHash:                          h32(v.EndBlockHash),
		ParentSharedBlobCarryOverTailBytes:    v.ParentSharedBlobCarryOverTailBytes,
		FinalSharedBlobCarryOverTailBytes:     v.FinalSharedBlobCarryOverTailBytes,
		L2L1Messages:                          list32(v.L2L1Messages),
		FilteredAddresses:                     addrs,
		ProgramVKs:                            list32(v.ProgramVKs),
		BlockCount:                            v.BlockCount,
		L2MessagingBlocksOffsets:              v.L2MessagingBlocksOffsets,
	})
	require.NoError(t, err)
	assert.Equal(t, vec.SSZ, hex.EncodeToString(got))
}

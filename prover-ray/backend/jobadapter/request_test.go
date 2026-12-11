package jobadapter

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guestProgramID is the routing id in the request fixtures.
const guestProgramID = "0x17d2e0660946012c80c5fe6bbecc2076a6f6f5aa58606efe66a14426d2ffe46f"

const invalidNumber = "not-a-number"

const referenceL2ExecutionRequest = "../../../rollup_spec/src/rollup_spec/prover_io/testdata/10-11-getZkL2ExecutionProofV1.request.json"

func hexAddress(t *testing.T, s string) (out [20]byte) {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	require.NoError(t, err)
	require.Len(t, b, 20)
	copy(out[:], b)
	return out
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return b
}

// TestDecodeL2ExecutionRequest_SingleBlock is the end-to-end golden: the single-block
// request fixture must decode to one payload whose framed SSZ is byte-for-byte
// the reference encoder's output (single_block_expected.ssz, a copy of
// utils/ssz/testdata/stateless_input_payload0.ssz). This pins the whole envelope
// path: chainConfig injection, executionRequests reduction, and SSZ encoding.
func TestDecodeL2ExecutionRequest_SingleBlock(t *testing.T) {
	req, err := DecodeL2ExecutionRequest(readFixture(t, "request_single_block.json"))
	require.NoError(t, err)

	assert.Equal(t, uint64(59144), req.ChainID)
	assert.Equal(t, "Amsterdam", req.ForkName)
	assert.Equal(t, hexAddress(t, "0x000F3df6D732807Ef1319fB7B8bB8522d0Beac02"), req.SystemContracts.BeaconRoots,
		"beaconRoots")
	assert.Equal(t, hexAddress(t, "0x0000F90827F1C53a10cb7A02335B175320002935"), req.SystemContracts.HistoryStorage,
		"historyStorage")
	assert.Equal(t, hexAddress(t, "0x94d4a7449B968b839dcbc64A61F195CA300986ae"), req.SystemContracts.Deposit,
		"deposit")
	assert.Equal(t, hexAddress(t, "0x66355689a9f067eeb9dc9d899E4192676988279C"), req.SystemContracts.WithdrawalRequest,
		"withdrawalRequest")
	assert.Equal(t, hexAddress(t, "0xF0e003F0dE2d583Ae28FA8cBF66aa096CdAce3ff"),
		req.SystemContracts.ConsolidationRequest, "consolidationRequest")
	assert.Equal(t, hexAddress(t, "0x0000BFF46984E3725691FA540A8C7589300D8282"),
		req.SystemContracts.BuilderDepositRequest, "builderDepositRequest")
	assert.Equal(t, hexAddress(t, "0x000064D678505AD48F8CCB093BC65613800E8282"),
		req.SystemContracts.BuilderExitRequest, "builderExitRequest")

	wantID, err := hex.DecodeString(strings.TrimPrefix(guestProgramID, "0x"))
	require.NoError(t, err)
	assert.Equal(t, wantID, req.GuestProgramID)

	require.Len(t, req.Payloads, 1)
	assert.Equal(t, uint64(1000501), req.Payloads[0].BlockNumber)
	assert.Empty(t, req.Payloads[0].ForcedTransactions)

	wantSSZ := readFixture(t, "single_block_expected.ssz")
	assert.Equal(t, wantSSZ, req.Payloads[0].FramedSSZ,
		"framed SSZ must equal the reference encoder output")
}

// Compare against the guest-owned fixture of each fork to detect encoder/decoder drift.
func TestDecodeL2ExecutionRequest_Regression_GuestFixture(t *testing.T) {
	for _, tc := range []struct{ fork, request, guestInput string }{
		{"Osaka", "request_guest_fixture.json", "stateless_input.ssz"},
		{"Amsterdam", "request_guest_fixture_amsterdam.json", "stateless_input_amsterdam.ssz"},
	} {
		t.Run(tc.fork, func(t *testing.T) {
			req, err := DecodeL2ExecutionRequest(readFixture(t, tc.request))
			require.NoError(t, err, "decode the guest fixture's JSON request")
			assert.Equal(t, tc.fork, req.ForkName)
			want, err := os.ReadFile("../../../riscv-guests/l2_execution/test/testdata/" + tc.guestInput)
			require.NoError(t, err, "read the guest's executable SSZ fixture")
			assert.Equal(t, want, ssz.EncodeExtendedInput(buildExtendedInput(req)),
				"JSON requests must encode exactly the input accepted by the guest of their fork")
		})
	}
}

// TestDecodeL2ExecutionRequest_MultiBlock verifies that a request with M > 1 payloads
// decodes to M payloads with the block numbers in range order. The decoder
// does not reject multi-block; the adapter does (single-block only for now).
func TestDecodeL2ExecutionRequest_MultiBlock(t *testing.T) {
	req, err := DecodeL2ExecutionRequest(readFixture(t, "request_multi_block.json"))
	require.NoError(t, err)

	require.Len(t, req.Payloads, 2)
	assert.Equal(t, uint64(1000501), req.Payloads[0].BlockNumber)
	assert.Equal(t, uint64(1000502), req.Payloads[1].BlockNumber)
	assert.Len(t, req.Payloads[0].ForcedTransactions, 1)
	assert.Len(t, req.Payloads[1].ForcedTransactions, 2)
}

// TestDecodeL2ExecutionRequest_ReferenceFixture verifies the Go decoder accepts the
// language-neutral V1 request fixture from rollup_spec.
func TestDecodeL2ExecutionRequest_ReferenceFixture(t *testing.T) {
	data, err := os.ReadFile(referenceL2ExecutionRequest)
	require.NoError(t, err)

	req, err := DecodeL2ExecutionRequest(data)
	require.NoError(t, err)

	assert.Equal(t, uint64(59144), req.ChainID)
	assert.Equal(t, "Amsterdam", req.ForkName)
	require.Len(t, req.Payloads, 2)
	assert.Equal(t, uint64(10), req.Payloads[0].BlockNumber)
	assert.Equal(t, uint64(11), req.Payloads[1].BlockNumber)
	assert.Len(t, req.Payloads[0].ForcedTransactions, 1)
	assert.Len(t, req.Payloads[1].ForcedTransactions, 2)
}

// TestDecodeL2ExecutionRequest_InvalidRequestShape sweeps the envelope error paths: each
// case breaks one required field or type in the valid single-block request and
// asserts an error naming it. Valid forcedTransactions are accepted by the
// decoder; Runner rejects them later only because the backend does not support
// proving them yet.
func TestDecodeL2ExecutionRequest_InvalidRequestShape(t *testing.T) {
	base := readFixture(t, "request_single_block.json")

	pr := func(o map[string]any) map[string]any {
		return o[proofRequestKey].(map[string]any)
	}
	payload0 := func(o map[string]any) map[string]any {
		return pr(o)["payloads"].([]any)[0].(map[string]any)
	}
	npr := func(o map[string]any) map[string]any {
		return payload0(o)[statelessInputKey].(map[string]any)[newPayloadRequestKey].(map[string]any)
	}
	chainConfig := func(o map[string]any) map[string]any {
		return pr(o)[chainConfigKey].(map[string]any)
	}
	execPayload := func(o map[string]any) map[string]any {
		return npr(o)[executionPayloadKey].(map[string]any)
	}
	rollupExtension := func(o map[string]any) map[string]any {
		return payload0(o)[rollupExtensionKey].(map[string]any)
	}
	validForcedTx := func() map[string]any {
		return map[string]any{
			numberKey:      16,
			deadlineKey:    1000599,
			signedTxRlpKey: "0x02f86b",
			acceptanceKey:  forcedTxIncluded,
		}
	}

	//nolint:goconst
	cases := []struct {
		name    string
		mutate  func(o map[string]any)
		wantErr string
	}{
		{"MissingGuestProgramID",
			func(o map[string]any) { delete(o, guestProgramIDKey) },
			guestProgramIDKey},
		{"MissingProvingSystem",
			func(o map[string]any) { delete(o, provingSystemKey) },
			provingSystemKey},
		{"EmptyProvingSystem",
			func(o map[string]any) { o[provingSystemKey] = "" },
			provingSystemKey},
		{"ProgramVkPresent",
			func(o map[string]any) { o[programVkKey] = guestProgramID },
			programVkKey},
		{"MissingProofRequest",
			func(o map[string]any) { delete(o, proofRequestKey) },
			proofRequestKey},
		{"MissingChainConfig",
			func(o map[string]any) { delete(pr(o), chainConfigKey) },
			chainConfigKey},
		{"MissingL2MessageServiceAddress",
			func(o map[string]any) { delete(chainConfig(o), l2MessageServiceAddressKey) },
			l2MessageServiceAddressKey},
		{"BadL2MessageServiceAddress",
			func(o map[string]any) { chainConfig(o)[l2MessageServiceAddressKey] = "0x1234" },
			l2MessageServiceAddressKey},
		{"MissingCoinbase",
			func(o map[string]any) { delete(chainConfig(o), coinbaseKey) },
			coinbaseKey},
		{"BadCoinbase",
			func(o map[string]any) { chainConfig(o)[coinbaseKey] = "0x1234" },
			coinbaseKey},
		{"MissingSystemContracts",
			func(o map[string]any) { delete(chainConfig(o), systemContractsKey) },
			systemContractsKey},
		{"SystemContractsNotObject",
			func(o map[string]any) { chainConfig(o)[systemContractsKey] = "0x00" },
			systemContractsKey},
		{"MissingSystemContractAddress",
			func(o map[string]any) {
				delete(chainConfig(o)[systemContractsKey].(map[string]any), "builderExitRequest")
			},
			"systemContracts.builderExitRequest"},
		{"BadSystemContractAddress",
			func(o map[string]any) {
				chainConfig(o)[systemContractsKey].(map[string]any)["deposit"] = "0x1234"
			},
			"systemContracts.deposit"},
		{"MissingForkName",
			func(o map[string]any) { delete(pr(o)["chainConfig"].(map[string]any), forkNameKey) },
			forkNameKey},
		{"MissingChainID",
			func(o map[string]any) { delete(pr(o)["chainConfig"].(map[string]any), chainIDKey) },
			chainIDKey},
		{"MissingParentFtxRollingHash",
			func(o map[string]any) { delete(pr(o), parentFtxRollingHashKey) },
			parentFtxRollingHashKey},
		{"BadParentFtxRollingHash",
			func(o map[string]any) { pr(o)[parentFtxRollingHashKey] = "0x1234" },
			parentFtxRollingHashKey},
		{"MissingparentFtxNumber",
			func(o map[string]any) { delete(pr(o), parentFtxNumberKey) },
			parentFtxNumberKey},
		{"BadparentFtxNumber",
			func(o map[string]any) { pr(o)[parentFtxNumberKey] = invalidNumber },
			parentFtxNumberKey},
		{"MissingPayloads",
			func(o map[string]any) { delete(pr(o), payloadsKey) },
			payloadsKey},
		{"EmptyPayloads",
			func(o map[string]any) { pr(o)[payloadsKey] = []any{} },
			payloadsKey},
		{"PayloadsNotArray",
			func(o map[string]any) { pr(o)[payloadsKey] = map[string]any{} },
			payloadsKey},
		{"PayloadsNull",
			func(o map[string]any) { pr(o)[payloadsKey] = nil },
			payloadsKey},
		{"PayloadNotObject",
			func(o map[string]any) { pr(o)[payloadsKey] = []any{"not-an-object"} },
			"proofRequest.payloads[0]"},
		{"MissingStatelessInput",
			func(o map[string]any) { delete(payload0(o), statelessInputKey) },
			statelessInputKey},
		{"MissingRollupExtension",
			func(o map[string]any) { delete(payload0(o), rollupExtensionKey) },
			rollupExtensionKey},
		{"MissingForcedTransactions",
			func(o map[string]any) { delete(rollupExtension(o), forcedTransactionsKey) },
			forcedTransactionsKey},
		{"ForcedTransactionsNotArray",
			func(o map[string]any) { rollupExtension(o)[forcedTransactionsKey] = map[string]any{"x": 1} },
			forcedTransactionsKey},
		{"ForcedTransactionsNull",
			func(o map[string]any) { rollupExtension(o)[forcedTransactionsKey] = nil },
			forcedTransactionsKey},
		{"ForcedTransactionMissingNumber",
			func(o map[string]any) {
				tx := validForcedTx()
				delete(tx, numberKey)
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			numberKey},
		{"ForcedTransactionBadNumber",
			func(o map[string]any) {
				tx := validForcedTx()
				tx[numberKey] = invalidNumber
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			numberKey},
		{"ForcedTransactionMissingDeadline",
			func(o map[string]any) {
				tx := validForcedTx()
				delete(tx, deadlineKey)
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			deadlineKey},
		{"ForcedTransactionBadDeadline",
			func(o map[string]any) {
				tx := validForcedTx()
				tx[deadlineKey] = invalidNumber
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			deadlineKey},
		{"ForcedTransactionMissingSignedTx",
			func(o map[string]any) {
				tx := validForcedTx()
				delete(tx, signedTxRlpKey)
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			signedTxRlpKey},
		{"ForcedTransactionBadSignedTx",
			func(o map[string]any) {
				tx := validForcedTx()
				tx[signedTxRlpKey] = "02f86b"
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			signedTxRlpKey},
		{"ForcedTransactionMissingAcceptance",
			func(o map[string]any) {
				tx := validForcedTx()
				delete(tx, acceptanceKey)
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			acceptanceKey},
		{"ForcedTransactionAcceptanceNotString",
			func(o map[string]any) {
				tx := validForcedTx()
				tx[acceptanceKey] = 123
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			acceptanceKey},
		{"ForcedTransactionBadAcceptance",
			func(o map[string]any) {
				tx := validForcedTx()
				tx[acceptanceKey] = "NOPE"
				rollupExtension(o)[forcedTransactionsKey] = []any{tx}
			},
			acceptanceKey},
		{"ExecutionRequestsNonEmpty",
			func(o map[string]any) { npr(o)[executionRequestsKey] = []any{map[string]any{}} },
			executionRequestsKey},
		{"ExecutionRequestsNotArray",
			func(o map[string]any) { npr(o)[executionRequestsKey] = map[string]any{"x": 1} },
			executionRequestsKey},
		{"ExecutionRequestsNull",
			func(o map[string]any) { npr(o)[executionRequestsKey] = nil },
			executionRequestsKey},
		{"GuestProgramIDNotString",
			func(o map[string]any) { o[guestProgramIDKey] = 123 },
			guestProgramIDKey},
		{"GuestProgramIDNoPrefix",
			func(o map[string]any) { o[guestProgramIDKey] = strings.TrimPrefix(guestProgramID, "0x") },
			guestProgramIDKey},
		{"GuestProgramIDBadHex",
			func(o map[string]any) { o[guestProgramIDKey] = "0xzz" },
			guestProgramIDKey},
		{"GuestProgramIDWrongLength",
			func(o map[string]any) { o[guestProgramIDKey] = "0x1234" },
			guestProgramIDKey},
		{"ChainIDNotParseable",
			func(o map[string]any) { chainConfig(o)[chainIDKey] = invalidNumber },
			chainIDKey},
		{"MissingExecutionPayload",
			func(o map[string]any) { delete(npr(o), executionPayloadKey) },
			executionPayloadKey},
		{"MissingBlockNumber",
			func(o map[string]any) { delete(execPayload(o), blockNumberKey) },
			blockNumberKey},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var obj map[string]any
			require.NoError(t, json.Unmarshal(base, &obj))
			tc.mutate(obj)
			raw, err := json.Marshal(obj)
			require.NoError(t, err)

			_, err = DecodeL2ExecutionRequest(raw)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestDecodeL2ExecutionRequest_InvalidJSON asserts a clear error for garbage input.
func TestDecodeL2ExecutionRequest_InvalidJSON(t *testing.T) {
	_, err := DecodeL2ExecutionRequest([]byte("not json"))
	require.Error(t, err)
}

// TestDecodeL2ExecutionRequest_ChainIDHexString verifies a chainId given as a 0x-hex
// quantity (not a JSON number) is accepted, matching the reference's _u64.
func TestDecodeL2ExecutionRequest_ChainIDHexString(t *testing.T) {
	var obj map[string]any
	require.NoError(t, json.Unmarshal(readFixture(t, "request_single_block.json"), &obj))
	obj[proofRequestKey].(map[string]any)[chainConfigKey].(map[string]any)[chainIDKey] = "0xe708"
	raw, err := json.Marshal(obj)
	require.NoError(t, err)

	req, err := DecodeL2ExecutionRequest(raw)
	require.NoError(t, err)
	assert.Equal(t, uint64(59144), req.ChainID)
}

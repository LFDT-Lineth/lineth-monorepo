package backend

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Expected public inputs of the Linea mainnet window: Osaka blocks
// 27434569-27434718 as one l2-execution input, the asset of the
// testdata/linea-mainnet-osaka-27434569-27434718 release.
const (
	mainnetWindowBlockCount     = 150
	mainnetWindowEndBlockNumber = 27434718
	mainnetWindowEndBlockHash   = "9f4169567e1dbf46f8ad23d4edf665b2c4cd74098d29a2f0b72aefb7a4e7b967"
)

// Positions in the SSZ public inputs of an l2-execution guest output.
const (
	l2ExecutionEndBlockHashPos   = 32
	l2ExecutionEndBlockNumberPos = 64
)

// mainnetWindow skips the test unless MAINNET_WINDOW names the window input,
// and returns its bytes.
func mainnetWindow(t *testing.T) []byte {
	t.Helper()
	path := os.Getenv("MAINNET_WINDOW")
	if path == "" {
		t.Skip("set MAINNET_WINDOW to the path of linea_mainnet_osaka_27434569_27434718.ssz")
	}
	window, err := os.ReadFile(path) //nolint:gosec // G703: test-controlled path
	require.NoError(t, err, "reading the window input")
	return window
}

// checkMainnetWindowOutput checks the block count and end block number of a
// guest output of the window, or of MAINNET_WINDOW_BLOCKS blocks starting at
// block MAINNET_WINDOW_FIRST of the window (1-based, default 1), and the end
// block hash against mainnet for the whole window.
func checkMainnetWindowOutput(t *testing.T, out []byte) {
	t.Helper()
	blocks, first := uint64(mainnetWindowBlockCount), uint64(1)
	if s := os.Getenv("MAINNET_WINDOW_BLOCKS"); s != "" {
		n, err := strconv.ParseUint(s, 10, 64)
		require.NoError(t, err, "parsing MAINNET_WINDOW_BLOCKS")
		blocks = n
	}
	if s := os.Getenv("MAINNET_WINDOW_FIRST"); s != "" {
		n, err := strconv.ParseUint(s, 10, 64)
		require.NoError(t, err, "parsing MAINNET_WINDOW_FIRST")
		first = n
	}
	pi := out[guestOutputHashSize+guestOutputSchemaIDSize:]
	assert.Equal(t, blocks, binary.LittleEndian.Uint64(pi[l2ExecutionBlockCountPos:]), "block count")
	assert.Equal(t, uint64(mainnetWindowEndBlockNumber)-mainnetWindowBlockCount+first-1+blocks,
		binary.LittleEndian.Uint64(pi[l2ExecutionEndBlockNumberPos:]), "end block number")
	if blocks == mainnetWindowBlockCount {
		assert.Equal(t, mainnetWindowEndBlockHash, hex.EncodeToString(pi[l2ExecutionEndBlockHashPos:l2ExecutionEndBlockHashPos+32]), "end block hash")
	}
}

// TestMainnetWindow_DevZkVM runs dev-zkvm on the real Osaka l2-execution guest
// and the mainnet window, and checks the output against mainnet.
//
//	make -C riscv-guests/l2_execution compile
//	REAL_GUEST_TESTS=1 MAINNET_WINDOW=<path> go test ./backend -run TestMainnetWindow_DevZkVM -v -timeout 0
func TestMainnetWindow_DevZkVM(t *testing.T) {
	dir, id := realGuest(t)
	window := mainnetWindow(t)
	core, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir, GoGen: true})
	require.NoError(t, err, "building dev-zkvm core")

	start := time.Now()
	result := core.Prove(context.Background(), Job{ID: "mainnet-window", Type: ProofTypeL2Execution, GuestProgramID: id, Payload: window})
	require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
	t.Logf("dev-zkvm took %s", time.Since(start))

	checkMainnetWindowOutput(t, result.GuestOutput)
	assert.Equal(t, devmodeImage(t, result.GuestOutput[:guestOutputHashSize], id), result.ProofBytes,
		"the proof should be a devmode proof of the output hash")
}

// TestMainnetWindow_DevPartial runs dev-partial on the real Osaka l2-execution
// guest and the mainnet window: it traces every shard, checks every
// constraint, and checks the output against mainnet. SHARD_WORKERS sets the
// shards run at the same time (default 1); DEV_PARTIAL_SHARD_SIZE the shard
// size (default the dev-partial profile's).
//
//	make -C riscv-guests/l2_execution compile
//	REAL_GUEST_TESTS=1 MAINNET_WINDOW=<path> SHARD_WORKERS=20 \
//		go test ./backend -run TestMainnetWindow_DevPartial -v -timeout 0
func TestMainnetWindow_DevPartial(t *testing.T) {
	dir, id := realGuest(t)
	window := mainnetWindow(t)
	cfg := Config{Mode: ProverModeDevPartial, GuestsDir: dir, ShardWorkers: 1, GoGen: true}
	if s := os.Getenv("SHARD_WORKERS"); s != "" {
		workers, err := strconv.Atoi(s)
		require.NoError(t, err, "parsing SHARD_WORKERS")
		cfg.ShardWorkers = workers
	}
	if s := os.Getenv("DEV_PARTIAL_SHARD_SIZE"); s != "" {
		shardSize, err := strconv.ParseUint(s, 10, 64)
		require.NoError(t, err, "parsing DEV_PARTIAL_SHARD_SIZE")
		cfg.Profile = profile.DevPartial().WithShardSize(shardSize)
	}
	core, err := New(cfg)
	require.NoError(t, err, "building dev-partial core")

	start := time.Now()
	result := core.Prove(context.Background(), Job{ID: "mainnet-window", Type: ProofTypeL2Execution, GuestProgramID: id, Payload: window})
	require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
	t.Logf("dev-partial took %s with %d shard workers", time.Since(start), cfg.ShardWorkers)

	checkMainnetWindowOutput(t, result.GuestOutput)
	assert.Equal(t, devmodeImage(t, result.GuestOutput[:guestOutputHashSize], id), result.ProofBytes,
		"the proof should be a devmode proof of the output hash")
}

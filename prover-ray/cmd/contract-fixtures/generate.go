package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/cmd/contract-fixtures/internal/aggregation"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/consensys/gnark-crypto/ecc"
	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"github.com/sirupsen/logrus"
)

// proverVersion marks the responses as generated test data, not prover output.
const proverVersion = "contract-fixtures"

// blockTime is the seconds between two made-up L2 blocks.
const blockTime = 2

// The program VKs of the made-up proofs below the aggregation: the VK each
// rollup declares for its execution proofs, and the VK of the rollup proofs
// themselves. Their 4-byte limbs are below the KoalaBear modulus. The
// aggregation guest lists both in its output, so L1 must allow both.
var (
	executionProgramVK = hash32(bytes.Repeat([]byte{0x0e}, 32))
	rollupProgramVK    = hash32(bytes.Repeat([]byte{0x70}, 32))
)

// fixture is one generated file.
type fixture struct {
	Name string
	Body any
}

// blobFixture is one blob of a submitBlobs transaction: what its sidecar
// carries, and the versioned hash the contract reads with blobhash(i) and
// folds into the data rolling hash.
type blobFixture struct {
	Blob          hexBytes `json:"blob"`
	KZGCommitment hexBytes `json:"kzgCommitment"`
	KZGProof      hexBytes `json:"kzgProof"`
	VersionedHash hash32   `json:"versionedHash"`
}

// blobSubmission is the data of one submitBlobs call.
type blobSubmission struct {
	ParentDataRollingHash hash32        `json:"parentDataRollingHash"`
	StoredDataRollingHash hash32        `json:"storedDataRollingHash"`
	Blobs                 []blobFixture `json:"blobs"`
}

// calldataSubmission is the data of one submitDataAsCalldata call.
type calldataSubmission struct {
	CompressedData        hexBytes `json:"compressedData"`
	ParentDataRollingHash hash32   `json:"parentDataRollingHash"`
	StoredDataRollingHash hash32   `json:"storedDataRollingHash"`
	ChunkHash             hash32   `json:"chunkHash"`
}

// finalization is one finalizeBlocks call: the prover's response, in its
// wire format, and the values the call takes from the last finalized state.
type finalization struct {
	Parent   finalizedParent `json:"parent"`
	Response any             `json:"response"`
	// ForcedTransactions are the forced transactions it processes, which
	// the test stores on L1 first: L1 reads the final one's rolling hash from
	// its storage, and requires the next one's deadline to be past the end.
	ForcedTransactions []forcedTransaction `json:"forcedTransactions"`
	// SnarkPublicInputs are the two inputs of the L1 verifier, in decimal: the
	// public-input hash and the aggregation program VK, each mod r.
	SnarkPublicInputs [2]string `json:"snarkPublicInputs"`
}

// forcedTransaction is what L1 storeForcedTransaction records for one
// forced transaction. Only the last processed one's rolling hash enters the
// proof; the others are made up, non-zero as L1 requires.
type forcedTransaction struct {
	Number              uint64 `json:"number"`
	RollingHash         hash32 `json:"rollingHash"`
	BlockNumberDeadline uint64 `json:"blockNumberDeadline"`
}

// finalizedParent holds the last finalized values FinalizationDataV5 repeats.
type finalizedParent struct {
	BlockNumber                uint64 `json:"blockNumber"`
	BlockTimestamp             uint64 `json:"blockTimestamp"`
	L1RollingHashMessageNumber uint64 `json:"l1RollingHashMessageNumber"`
	ForcedTransactionNumber    uint64 `json:"forcedTransactionNumber"`
}

// position is where a finalization ends in the posted data: the data rolling
// hash after the chunk it ends in, and how many payload bytes of that chunk
// are left for the next finalization.
type position struct {
	RollingHash hash32
	TailBytes   uint64
}

// anchor is a submission transaction: the rolling hash after its last chunk,
// the only one L1 stores, and that chunk's payload size and kind.
type anchor struct {
	rollingHash    hash32
	lastPayloadLen int
	lastIsBlob     bool
}

// state is the last finalized state: where the previous finalization ended.
// The next finalization starts from it as its parent.
type state struct {
	// The last L2 block finalized: its number, timestamp and hash.
	blockNumber, blockTimestamp uint64
	blockHash                   hash32
	// Where data reading stopped: the anchor's data rolling hash and the
	// bytes left unread at its end (the tail).
	position position
	anchor   int // index in anchors, -1 at genesis
	// The L1→L2 message rolling hash and number last processed.
	l1L2RollingHash   hash32
	l1L2MessageNumber uint64
	// The forced-transaction rolling hash and number last processed; the
	// next forced transaction is ftxNumber + 1.
	ftxRollingHash hash32
	ftxNumber      uint64
}

type generator struct {
	scenario  Scenario
	rng       *rand.Rand
	kzg       *goethkzg.Context
	guest     aggregation.Guest
	finalized state
	anchors   []anchor
	submitted hash32 // the data rolling hash after the latest submission
	keys      map[hash32]bool
}

// errPosition is a finalization end the contract would reject.
var errPosition = errors.New("invalid finalization end")

// generate runs the steps of s in order and returns their fixtures, then the
// start state the contract test initializes from.
func generate(ctx context.Context, s Scenario, guest aggregation.Guest, kzg *goethkzg.Context) ([]fixture, error) {
	g := &generator{
		scenario: s,
		rng:      rand.New(rand.NewSource(s.Seed)), //nolint:gosec // G404: reproducible test data
		kzg:      kzg,
		guest:    guest,
		finalized: state{
			blockNumber: s.Start.BlockNumber, blockTimestamp: s.Start.BlockTimestamp, blockHash: s.Start.BlockHash,
			anchor:          -1,
			l1L2RollingHash: s.Start.L1L2RollingHash, l1L2MessageNumber: s.Start.L1L2MessageNumber,
			ftxRollingHash: s.Start.FtxRollingHash, ftxNumber: s.Start.ProcessedFtxNumber,
		},
		keys: map[hash32]bool{},
	}
	var out []fixture
	for i, st := range s.Steps {
		var (
			body any
			err  error
		)
		switch {
		case st.SubmitBlobs != nil:
			body, err = g.submitBlobs(i, *st.SubmitBlobs)
		case st.SubmitCalldata != nil:
			body = g.submitCalldata(i, *st.SubmitCalldata)
		default:
			body, err = g.finalize(ctx, i, *st.Finalize)
		}
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i, err)
		}
		out = append(out, fixture{Name: fmt.Sprintf("%02d-%s", i, st.kind()), Body: body})
	}
	return append(out, fixture{Name: "start", Body: g.start()}), nil
}

func (g *generator) submitBlobs(step int, s SubmitBlobs) (blobSubmission, error) {
	sub := blobSubmission{ParentDataRollingHash: g.submitted}
	for _, size := range s.PayloadSizes {
		payload := make([]byte, size)
		g.rng.Read(payload)
		blob, err := packBlobPayload(payload)
		if err != nil {
			return sub, err
		}
		commitment, err := g.kzg.BlobToKZGCommitment(blob, 1)
		if err != nil {
			return sub, fmt.Errorf("blob commitment: %w", err)
		}
		proof, err := g.kzg.ComputeBlobKZGProof(blob, commitment, 1)
		if err != nil {
			return sub, fmt.Errorf("blob proof: %w", err)
		}
		vh := versionedHash(commitment)
		g.submitted = foldDataRollingHash(g.submitted, vh)
		sub.Blobs = append(sub.Blobs, blobFixture{
			Blob: blob[:], KZGCommitment: commitment[:], KZGProof: proof[:], VersionedHash: vh,
		})
	}
	sub.StoredDataRollingHash = g.submitted
	g.anchors = append(g.anchors, anchor{g.submitted, s.PayloadSizes[len(s.PayloadSizes)-1], true})
	logrus.Infof("  step %d: %d blob(s), data rolling hash %s", step, len(s.PayloadSizes), hexOf(g.submitted[:]))
	return sub, nil
}

func (g *generator) submitCalldata(step int, s SubmitCalldata) calldataSubmission {
	data := make([]byte, s.PayloadSize)
	g.rng.Read(data)
	sub := calldataSubmission{CompressedData: data, ParentDataRollingHash: g.submitted, ChunkHash: calldataChunkHash(data)}
	g.submitted = foldDataRollingHash(g.submitted, sub.ChunkHash)
	sub.StoredDataRollingHash = g.submitted
	g.anchors = append(g.anchors, anchor{g.submitted, s.PayloadSize, false})
	logrus.Infof("  step %d: calldata, data rolling hash %s", step, hexOf(g.submitted[:]))
	return sub
}

// endPosition returns where finalization f stops reading data: it always
// stops in the latest submission, and it returns that submission's anchor
// index and the bytes left at its end for the next finalization (the tail).
// It refuses a stop that L1 finalizeBlocks (PR #4446) would reject:
//   - a tail on calldata: only a blob is shared between finalizations, so
//     calldata must be used up;
//   - a tail as long as the blob's payload or longer: f would use none of
//     the blob;
//   - at the parent's own submission, a tail that does not shrink: f would
//     use no new data.
func (g *generator) endPosition(f Finalize) (position, int, error) {
	if len(g.anchors) == 0 {
		return position{}, 0, fmt.Errorf("%w: nothing submitted yet", errPosition)
	}
	idx := len(g.anchors) - 1
	a := g.anchors[idx]
	end := position{a.rollingHash, f.FinalCarryOverTailBytes}
	parent := g.finalized
	switch {
	case end.TailBytes > 0 && !a.lastIsBlob:
		return end, idx, fmt.Errorf("%w: a tail is left only in a blob", errPosition)
	case end.TailBytes > 0 && end.TailBytes >= uint64(a.lastPayloadLen):
		return end, idx, fmt.Errorf("%w: tail %d not shorter than the blob's payload %d",
			errPosition, end.TailBytes, a.lastPayloadLen)
	case idx == parent.anchor && end.TailBytes >= parent.position.TailBytes:
		return end, idx, fmt.Errorf("%w: same transaction as its parent, so the tail must shrink", errPosition)
	}
	return end, idx, nil
}

// finalize builds made-up rollup proofs for f, chained from the last finalized
// state, runs the real aggregation guest on them, and writes its response.
func (g *generator) finalize(ctx context.Context, step int, f Finalize) (finalization, error) {
	end, anchorIdx, err := g.endPosition(f)
	if err != nil {
		return finalization{}, err
	}
	parent := g.finalized
	rollups := make([]aggregation.Rollup, len(f.Rollups))
	block, ts, blockHash := parent.blockNumber, parent.blockTimestamp, parent.blockHash
	for i, r := range f.Rollups {
		last := i == len(f.Rollups)-1
		pi := ssz.RollupPublicInputs{
			EndBlockNumber:         block + r.Blocks,
			EndBlockTimestamp:      ts + blockTime*r.Blocks,
			DynamicChainConfigHash: g.scenario.ChainConfig.hash(),
			ParentFtxRollingHash:   parent.ftxRollingHash,
			ParentFtxNumber:        parent.ftxNumber,
			EndFtxRollingHash:      parent.ftxRollingHash,
			EndProcessedFtxNumber:  parent.ftxNumber,
			// L1 sees only the first parent and the last end of the data
			// position; the rollups in between share the end.
			ParentDataRollingHash:              end.RollingHash,
			EndDataRollingHash:                 end.RollingHash,
			ParentSharedBlobCarryOverTailBytes: end.TailBytes,
			FinalSharedBlobCarryOverTailBytes:  end.TailBytes,
			ParentBlockHash:                    blockHash,
			EndBlockHash:                       g.randHash(),
			L2L1Messages:                       g.randHashes(r.L2L1Messages),
			FilteredAddresses:                  g.randAddresses(r.FilteredAddresses),
			ProgramVKs:                         [][32]byte{executionProgramVK},
			BlockCount:                         r.Blocks,
			L2MessagingBlocksOffsets:           slices.Clone(r.MessagingBlocks),
		}
		if i == 0 {
			pi.ParentDataRollingHash = parent.position.RollingHash
			pi.ParentSharedBlobCarryOverTailBytes = parent.position.TailBytes
		}
		// A rollup with no L1→L2 messages outputs a zero pair; the guest
		// forwards the last non-zero one.
		if last && f.L1L2Messages > 0 {
			pi.EndL1L2BridgeRollingHash = g.randHash()
			pi.EndL1L2BridgeRollingHashMessageNumber = parent.l1L2MessageNumber + f.L1L2Messages
		}
		if last && f.ProcessedFtx > 0 {
			pi.EndFtxRollingHash = g.randHash()
			pi.EndProcessedFtxNumber = parent.ftxNumber + f.ProcessedFtx
		}
		if i > 0 {
			pi.ParentFtxRollingHash = rollups[i-1].PublicInputs.EndFtxRollingHash
			pi.ParentFtxNumber = rollups[i-1].PublicInputs.EndProcessedFtxNumber
		}
		rollups[i] = aggregation.Rollup{PublicInputs: pi, StartBlockNumber: block + 1, ProgramVK: rollupProgramVK}
		block, ts, blockHash = pi.EndBlockNumber, pi.EndBlockTimestamp, pi.EndBlockHash
	}

	request, err := aggregation.BuildRequest(rollups)
	if err != nil {
		return finalization{}, err
	}
	out, err := aggregation.Run(ctx, g.guest, request)
	if err != nil {
		return finalization{}, err
	}
	pi := out.PublicInputs
	if pi.EndBlockHash == ([32]byte{}) {
		return finalization{}, fmt.Errorf("%w: zero end block hash", errPosition)
	}

	// Every key the contract must approve before this finalization; start
	// writes them as programKeys. The inner guests' keys come from the public
	// inputs: the aggregation guest lists each rollup's own key
	// (rollupProgramVK) and the execution keys it reports (executionProgramVK),
	// and the contract checks each against its approved set
	// (_validateProgramKeys).
	for _, k := range pi.ProgramVKs {
		g.keys[k] = true
	}
	// The aggregation guest's own key is not in the public inputs: it is the
	// proof's second public input. It is derived from the guest's ELF, so it is
	// taken from the run, not hard-coded.
	g.keys[out.ProgramVK] = true
	g.finalized = state{
		blockNumber: pi.EndBlockNumber, blockTimestamp: pi.EndBlockTimestamp, blockHash: pi.EndBlockHash,
		position: end, anchor: anchorIdx,
		l1L2RollingHash: parent.l1L2RollingHash, l1L2MessageNumber: parent.l1L2MessageNumber,
		ftxRollingHash: pi.EndFtxRollingHash, ftxNumber: pi.EndProcessedFtxNumber,
	}
	if pi.EndL1L2BridgeRollingHashMessageNumber != 0 {
		g.finalized.l1L2RollingHash = pi.EndL1L2BridgeRollingHash
		g.finalized.l1L2MessageNumber = pi.EndL1L2BridgeRollingHashMessageNumber
	}
	h := hash32(out.GuestOutput[:32])
	logrus.Infof("  step %d: blocks %d–%d, ends at (%s, tail %d), %d root(s), offsets %v, h %s",
		step, parent.blockNumber+1, pi.EndBlockNumber, hexOf(end.RollingHash[:]), end.TailBytes,
		len(pi.L2L1Roots), pi.L2MessagingBlocksOffsets, hexOf(h[:]))

	return finalization{
		ForcedTransactions: g.forcedTransactions(parent, pi.EndFtxRollingHash, f.ProcessedFtx),
		Parent: finalizedParent{
			BlockNumber: parent.blockNumber, BlockTimestamp: parent.blockTimestamp,
			L1RollingHashMessageNumber: parent.l1L2MessageNumber, ForcedTransactionNumber: parent.ftxNumber,
		},
		Response: jobadapter.AggregationResponse(backend.Result{
			ProofBytes: out.Proof, ProgramVK: out.ProgramVK, VerifierHash: out.VerifierHash,
			AggregationPublicInputs: pi,
		}, parent.blockNumber+1, proverVersion),
		SnarkPublicInputs: [2]string{modR(h), modR(out.ProgramVK)},
	}, nil
}

// forcedTransactions returns the n forced transactions after parent's, the
// last with rolling hash end. The j-th gets the deadline parent block + j:
// deadlines then rise strictly, as L1 requires, each falls in the blocks
// that process it, and the next finalization's first one is past this end.
func (g *generator) forcedTransactions(parent state, end hash32, n uint64) []forcedTransaction {
	out := make([]forcedTransaction, n)
	for j := range out {
		out[j] = forcedTransaction{
			Number:              parent.ftxNumber + uint64(j) + 1,
			BlockNumberDeadline: parent.blockNumber + uint64(j) + 1,
		}
		if uint64(j) < n-1 {
			out[j].RollingHash = g.randHash()
		} else {
			out[j].RollingHash = end
		}
	}
	return out
}

// startState is what a contract test initializes from: the scenario's start,
// the genesis data position, the verifier's chain configuration, and every
// program key the finalizations use, which L1 must allow.
type startState struct {
	Start
	DataRollingHash    hash32                        `json:"dataRollingHash"`
	DataTailBytes      uint64                        `json:"dataTailBytes"`
	ChainConfiguration []chainConfigurationParameter `json:"chainConfiguration"`
	ChainConfigHash    hash32                        `json:"chainConfigurationHash"`
	ProgramKeys        []hash32                      `json:"programKeys"`
}

func (g *generator) start() startState {
	keys := make([]hash32, 0, len(g.keys))
	for k := range g.keys {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b hash32) int { return bytes.Compare(a[:], b[:]) })
	return startState{
		Start:              g.scenario.Start,
		ChainConfiguration: g.scenario.ChainConfig.parameters(),
		ChainConfigHash:    g.scenario.ChainConfig.hash(),
		ProgramKeys:        keys,
	}
}

// modR is rollup_spec l1_rollup.snark_public_inputs for one input: the 32
// bytes read big-endian, reduced mod the BN254 scalar field order, in decimal.
func modR(b [32]byte) string {
	return new(big.Int).Mod(new(big.Int).SetBytes(b[:]), ecc.BN254.ScalarField()).String()
}

func (g *generator) randHash() hash32 {
	var h hash32
	g.rng.Read(h[:])
	return h
}

func (g *generator) randHashes(n int) [][32]byte {
	out := make([][32]byte, n)
	for i := range out {
		out[i] = g.randHash()
	}
	return out
}

func (g *generator) randAddresses(n int) [][20]byte {
	out := make([][20]byte, n)
	for i := range out {
		g.rng.Read(out[i][:])
	}
	return out
}

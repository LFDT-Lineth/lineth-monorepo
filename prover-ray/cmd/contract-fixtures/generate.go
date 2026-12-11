package main

import (
	"bytes"
	"fmt"
	"math/big"
	"math/rand"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"golang.org/x/crypto/sha3"
)

// proverVersion marks responses as generated test data, not prover output.
const proverVersion = "contract-fixtures"

// Fixture is one generated file: a submission or a finalization.
type Fixture struct {
	Name string
	Body any
}

// Submission is the data of one submitBlobs or submitDataAsCalldata call.
type Submission struct {
	Kind                  string      `json:"kind"`
	ParentDataRollingHash hash32      `json:"parentDataRollingHash"`
	EndDataRollingHash    hash32      `json:"endDataRollingHash"`
	Blobs                 []blobChunk `json:"blobs,omitempty"`
	Calldata              hexBytes    `json:"calldata,omitempty"`
	CalldataChunkHash     *hash32     `json:"calldataChunkHash,omitempty"`
}

// Finalization is the prover's response for one finalization, in the
// getZkRollupAggregationProofV1 wire format, with the two numbers the L1
// verifier receives, so a test can check them without recomputing.
type Finalization struct {
	ProverResponse    jobadapter.AggregationResponse `json:"proverResponse"`
	PublicInputHash   hash32                         `json:"publicInputHash"`
	SnarkPublicInputs [2]string                      `json:"snarkPublicInputs"`

	// proof is the proof behind ProverResponse, kept for tests to verify.
	proof plonk.Proof
}

// generator carries what each step must continue from.
type generator struct {
	scenario  Scenario
	rng       *rand.Rand
	kzg       *goethkzg.Context
	finalized StartState
	// anchored is the data rolling hash after the last submission.
	anchored hash32
}

// generate runs the steps of s in order and returns their fixtures.
func generate(s Scenario) ([]Fixture, error) {
	kzg, err := goethkzg.NewContext4096Secure()
	if err != nil {
		return nil, fmt.Errorf("KZG setup: %w", err)
	}
	g := &generator{
		scenario:  s,
		rng:       rand.New(rand.NewSource(s.Seed)), // #nosec G404 -- test data
		kzg:       kzg,
		finalized: s.Start,
		anchored:  s.Start.DataRollingHash,
	}
	var out []Fixture
	for i, st := range s.Steps {
		var (
			f   Fixture
			err error
		)
		switch {
		case st.SubmitBlobs != nil:
			f, err = g.submitBlobs(*st.SubmitBlobs)
		case st.SubmitCalldata != nil:
			f, err = g.submitCalldata(*st.SubmitCalldata)
		default:
			f, err = g.finalize(*st.Finalize)
		}
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i, err)
		}
		f.Name = fmt.Sprintf("%02d-%s", i, f.Name)
		out = append(out, f)
	}
	return out, nil
}

// foldDataRollingHash is rollup_spec rollup.DataRollingHashWitness.hash:
// keccak256(parentDataRollingHash || chunkHash).
func foldDataRollingHash(parent, chunkHash hash32) hash32 {
	return hash32(keccak256(parent[:], chunkHash[:]))
}

func (g *generator) submitBlobs(s SubmitBlobs) (Fixture, error) {
	sub := Submission{Kind: "blobs", ParentDataRollingHash: g.anchored}
	for _, size := range s.PayloadSizes {
		chunk, err := newBlobChunk(g.kzg, g.rng, size)
		if err != nil {
			return Fixture{}, err
		}
		g.anchored = foldDataRollingHash(g.anchored, chunk.VersionedHash)
		sub.Blobs = append(sub.Blobs, chunk)
	}
	sub.EndDataRollingHash = g.anchored
	return Fixture{Name: "submission-blobs", Body: sub}, nil
}

func (g *generator) submitCalldata(s SubmitCalldata) (Fixture, error) {
	if s.PayloadSize <= 0 {
		return Fixture{}, fmt.Errorf("calldata payload size %d must be positive", s.PayloadSize)
	}
	data := make([]byte, s.PayloadSize)
	g.rng.Read(data)
	chunkHash := hash32(keccak256(data))
	sub := Submission{
		Kind:                  "calldata",
		ParentDataRollingHash: g.anchored,
		Calldata:              data,
		CalldataChunkHash:     &chunkHash,
	}
	g.anchored = foldDataRollingHash(g.anchored, chunkHash)
	sub.EndDataRollingHash = g.anchored
	return Fixture{Name: "submission-calldata", Body: sub}, nil
}

func (g *generator) finalize(f Finalize) (Fixture, error) {
	if f.Blocks == 0 {
		return Fixture{}, fmt.Errorf("a finalization must cover at least one block")
	}
	// L1 finalize_rollup rejects offsets that are not strictly increasing in
	// [1, blocks].
	previous := uint16(0)
	for _, o := range f.MessagingBlocksOffsets {
		if o <= previous || uint64(o) > f.Blocks {
			return Fixture{}, fmt.Errorf(
				"messaging block offsets %v: not increasing in [1, %d]",
				f.MessagingBlocksOffsets, f.Blocks)
		}
		previous = o
	}
	parent := g.finalized
	end := StartState{
		BlockNumber:        parent.BlockNumber + f.Blocks,
		BlockTimestamp:     parent.BlockTimestamp + f.TimestampDelta,
		BlockHash:          g.randHash(),
		DataRollingHash:    g.anchored,
		CarryOverTailBytes: f.FinalCarryOverTailBytes,
		L1L2RollingHash:    parent.L1L2RollingHash,
		L1L2MessageNumber:  parent.L1L2MessageNumber + f.L1L2Messages,
		FtxRollingHash:     parent.FtxRollingHash,
		ProcessedFtxNumber: parent.ProcessedFtxNumber + f.ProcessedFtx,
	}
	if f.L1L2Messages > 0 {
		end.L1L2RollingHash = g.randHash()
	}
	if f.ProcessedFtx > 0 {
		end.FtxRollingHash = g.randHash()
	}

	pi := backend.AggregationPublicInputs{
		EndBlockNumber:                        end.BlockNumber,
		EndBlockTimestamp:                     end.BlockTimestamp,
		EndL1L2BridgeRollingHash:              end.L1L2RollingHash,
		EndL1L2BridgeRollingHashMessageNumber: end.L1L2MessageNumber,
		DynamicChainConfigHash:                g.scenario.ChainConfig.hash(),
		ParentFtxRollingHash:                  parent.FtxRollingHash,
		ParentFtxNumber:                       parent.ProcessedFtxNumber,
		EndFtxRollingHash:                     end.FtxRollingHash,
		EndProcessedFtxNumber:                 end.ProcessedFtxNumber,
		ParentDataRollingHash:                 parent.DataRollingHash,
		EndDataRollingHash:                    end.DataRollingHash,
		ParentBlockHash:                       parent.BlockHash,
		EndBlockHash:                          end.BlockHash,
		ParentSharedBlobCarryOverTailBytes:    parent.CarryOverTailBytes,
		FinalSharedBlobCarryOverTailBytes:     end.CarryOverTailBytes,
		L2L1TreeDepth:                         f.L2L1TreeDepth,
		L2L1Roots:                             g.randHashes(f.L2L1Roots),
		FilteredAddresses:                     g.randAddresses(f.FilteredAddresses),
		ProgramVKs:                            g.randHashes(f.ProgramVKs),
		L2MessagingBlocksOffsets:              append([]uint16{}, f.MessagingBlocksOffsets...),
	}
	piHash := hash32(backend.AggregationPublicInputHash(pi))
	vk := g.scenario.AggregationProgramVK

	pub, err := devmode.GnarkPublicInputs(piHash, vk)
	if err != nil {
		return Fixture{}, err
	}
	proof, err := devmode.GnarkProve(pub)
	if err != nil {
		return Fixture{}, err
	}
	proofBytes, err := devmode.GnarkEncode(proof)
	if err != nil {
		return Fixture{}, err
	}

	g.finalized = end
	resp := jobadapter.NewAggregationResponse(backend.Result{
		ProofBytes:              proofBytes,
		ProgramVK:               vk,
		AggregationPublicInputs: pi,
	}, parent.BlockNumber+1, proverVersion)
	return Fixture{
		Name: fmt.Sprintf("finalization-%d-%d", parent.BlockNumber+1, end.BlockNumber),
		Body: Finalization{
			ProverResponse:    resp,
			PublicInputHash:   piHash,
			SnarkPublicInputs: snarkPublicInputs(piHash, vk),
			proof:             proof,
		},
	}, nil
}

// snarkPublicInputs is rollup_spec l1_rollup.snark_public_inputs: the
// public-input hash and the aggregation program VK, each read big-endian and
// reduced mod the BN254 scalar field order, in decimal.
func snarkPublicInputs(piHash, vk hash32) [2]string {
	r := ecc.BN254.ScalarField()
	reduce := func(h hash32) string {
		return new(big.Int).Mod(new(big.Int).SetBytes(h[:]), r).String()
	}
	return [2]string{reduce(piHash), reduce(vk)}
}

// hash is rollup_spec block.ChainConfig.hash: keccak256 over one 32-byte word
// per field, the two numbers then the seven addresses, in the order the
// verifier's chain-configuration parameters are supplied.
func (c ChainConfig) hash() [32]byte {
	params := c.parameters()
	words := make([][]byte, 0, len(params))
	for _, p := range params {
		words = append(words, p.Value[:])
	}
	return keccak256(words...)
}

// chainConfigurationParameter is the verifier constructor's
// IPlonkVerifier.ChainConfigurationParameter.
type chainConfigurationParameter struct {
	Value hash32 `json:"value"`
	Name  string `json:"name"`
}

func (c ChainConfig) parameters() []chainConfigurationParameter {
	word := func(v uint64) hash32 {
		var w hash32
		new(big.Int).SetUint64(v).FillBytes(w[:])
		return w
	}
	addr := func(a address) hash32 {
		var w hash32
		copy(w[12:], a[:])
		return w
	}
	return []chainConfigurationParameter{
		{word(c.ChainID), "chainId"},
		{word(c.BaseFee), "baseFee"},
		{addr(c.Coinbase), "coinbase"},
		{addr(c.L2MessageService), "l2MessageServiceAddress"},
		{addr(c.Deposit), "deposit"},
		{addr(c.WithdrawalRequest), "withdrawalRequest"},
		{addr(c.ConsolidationRequest), "consolidationRequest"},
		{addr(c.BuilderDepositRequest), "builderDepositRequest"},
		{addr(c.BuilderExitRequest), "builderExitRequest"},
	}
}

func keccak256(parts ...[]byte) [32]byte {
	h := sha3.NewLegacyKeccak256()
	for _, p := range parts {
		h.Write(p)
	}
	return [32]byte(h.Sum(nil))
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

// randAddresses returns n random addresses, sorted ascending by byte value as
// the public input requires (rollup_spec prover_io README).
func (g *generator) randAddresses(n int) [][20]byte {
	out := make([][20]byte, n)
	for i := range out {
		g.rng.Read(out[i][:])
	}
	slices.SortFunc(out, func(a, b [20]byte) int { return bytes.Compare(a[:], b[:]) })
	return out
}

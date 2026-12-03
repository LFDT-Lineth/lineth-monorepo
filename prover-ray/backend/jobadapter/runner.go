// Package jobadapter turns coordinator proof requests into backend jobs.
//
// Runner is the shared request-to-proof path used by protocol adapters such as
// the filesystem queue. It dispatches a typed request to the matching decoder,
// builds a backend.Job, calls the Prover, and formats the response body.
package jobadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/nativerunner"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
)

// ProofTypeForName selects the proof type from the request filename, which the
// coordinator names by endpoint. Unknown names default to L2 execution.
func ProofTypeForName(name string) backend.ProofType {
	switch {
	case strings.Contains(name, "getZkRollupAggregationProofV1"):
		return backend.ProofTypeRollupAggregation
	case strings.Contains(name, "getZkRollupProofV1"):
		return backend.ProofTypeRollup
	default:
		return backend.ProofTypeL2Execution
	}
}

// Prover is the proving engine: it receives a backend.Job and returns the proof
// result. backend.Core satisfies this role; tests use a mock so they never need
// to build a circuit.
type Prover interface {
	Prove(ctx context.Context, job backend.Job) backend.Result
}

// Runner owns the request-to-proof flow: decode the coordinator request body,
// build a backend.Job, call the prover, and format the response.
type Runner struct {
	prover          Prover
	proverVersion   string
	mode            backend.ProverMode
	nativeRunnerBin string
}

// RunnerOption configures a Runner.
type RunnerOption func(*Runner)

// WithMode sets the prover mode; the default is backend.ProverModeFull.
func WithMode(m backend.ProverMode) RunnerOption {
	return func(r *Runner) { r.mode = m }
}

// WithNativeRunnerBin sets the path to the native l2_execution_runner binary,
// optional in dev-zkvm and dev-partial.
func WithNativeRunnerBin(path string) RunnerOption {
	return func(r *Runner) { r.nativeRunnerBin = path }
}

// RunRequest is one raw coordinator request plus the proof type selected by
// the protocol adapter.
type RunRequest struct {
	ID   string
	Type backend.ProofType
	Body []byte
}

// RunStatus is the normalized outcome status for one request body.
type RunStatus string

const (
	RunStatusSuccess RunStatus = "success"
	RunStatusFailed  RunStatus = "failed"
)

// FailureCode classifies a failed outcome. Keeping a code, rather than a bool,
// lets callers act on the failure kind (retry, alert, etc.).
type FailureCode string

const (
	FailureCodeOOM           FailureCode = "oom"
	FailureCodeInternalError FailureCode = "internal_error"
	FailureCodeInvalidInput  FailureCode = "invalid_input"
)

// RunResult is the outcome for one request body. Callers write ResponseBody
// back to their queue and use Status/FailureCode for protocol-specific result
// handling such as archive suffixes.
type RunResult struct {
	ResponseBody any
	Status       RunStatus
	FailureCode  FailureCode
	Err          error
}

// NewRunner creates the reusable request-to-proof runner.
func NewRunner(prover Prover, proverVersion string, opts ...RunnerOption) (*Runner, error) {
	if prover == nil {
		return nil, fmt.Errorf("jobadapter.NewRunner: prover must not be nil")
	}
	if proverVersion == "" {
		return nil, fmt.Errorf("jobadapter.NewRunner: proverVersion must be set")
	}
	r := &Runner{prover: prover, proverVersion: proverVersion, mode: backend.ProverModeFull}
	for _, opt := range opts {
		opt(r)
	}
	return r, nil
}

// responseVersion suffixes the prover version with the mode for dev modes.
func (r *Runner) responseVersion() string {
	if r.mode.IsDev() {
		return r.proverVersion + "-" + string(r.mode)
	}
	return r.proverVersion
}

// Run runs one raw request. Decode, validation, and proof failures all map to a
// response body rather than a returned error.
func (r *Runner) Run(ctx context.Context, req RunRequest) RunResult {
	switch req.Type {
	case backend.ProofTypeL2Execution:
		return r.runL2Execution(ctx, req)
	case backend.ProofTypeRollup:
		return r.runRollup(ctx, req)
	case backend.ProofTypeRollupAggregation:
		return r.runAggregation(ctx, req)
	default:
		return failedRunResult(req.ID, FailureCodeInvalidInput, fmt.Errorf(
			"proof type %q is not supported: %w", req.Type, backend.ErrNotImplemented))
	}
}

func (r *Runner) runL2Execution(ctx context.Context, runReq RunRequest) RunResult {
	req, err := DecodeL2ExecutionRequest(runReq.Body)
	if err != nil {
		return failedRunResult(runReq.ID, FailureCodeInvalidInput, err)
	}

	if r.mode == backend.ProverModeDevZkVM || r.mode == backend.ProverModeDevPartial {
		return r.runL2ExecutionExtended(ctx, runReq, req)
	}

	// dev-mock accepts ranges and forced transactions (it runs no guest);
	// dev-zkvm and dev-partial are handled above. full supports a single block
	// only, today.
	if r.mode != backend.ProverModeDevMock {
		if len(req.Payloads) != 1 {
			return failedRunResult(runReq.ID, FailureCodeInvalidInput, fmt.Errorf(
				"multi-block requests are not supported (got %d payloads): %w",
				len(req.Payloads), backend.ErrNotImplemented))
		}
		if len(req.Payloads[0].ForcedTransactions) != 0 {
			return failedRunResult(runReq.ID, FailureCodeInvalidInput, fmt.Errorf(
				"forced transactions are not supported (got %d): %w",
				len(req.Payloads[0].ForcedTransactions), backend.ErrNotImplemented))
		}
	}

	startBlock := req.Payloads[0].BlockNumber
	endBlock := req.Payloads[len(req.Payloads)-1].BlockNumber
	result := r.prover.Prove(ctx, backend.Job{
		ID:             runReq.ID,
		Type:           runReq.Type,
		GuestProgramID: [32]byte(req.GuestProgramID),
		StartBlock:     startBlock,
		EndBlock:       endBlock,
		Payload:        req.Payloads[0].FramedSSZ,
	})
	if result.Status != backend.ResultStatusOK {
		return proverFailure(runReq.ID, result)
	}
	return RunResult{
		ResponseBody: newExecutionResponse(result, startBlock, r.responseVersion()),
		Status:       RunStatusSuccess,
	}
}

// runRollup decodes a rollup request, proves, and shapes the V1 response. The
// block range comes from the embedded l2-execution proofs (decoder-guaranteed
// non-empty).
func (r *Runner) runRollup(ctx context.Context, runReq RunRequest) RunResult {
	req, err := DecodeRollupRequest(runReq.Body)
	if err != nil {
		return failedRunResult(runReq.ID, FailureCodeInvalidInput, err)
	}

	startBlock := req.L2ExecutionProofs[0].StartBlockNumber
	endBlock := req.L2ExecutionProofs[len(req.L2ExecutionProofs)-1].PublicInputs.EndBlockNumber

	// dev-zkvm and dev-partial run the rollup guest on this input; the other
	// modes get none.
	var payload []byte
	if r.mode == backend.ProverModeDevZkVM || r.mode == backend.ProverModeDevPartial {
		in, err := buildRollupInput(req)
		if err == nil {
			payload, err = ssz.EncodeRollupInput(in)
		}
		if err != nil {
			return failedRunResult(runReq.ID, FailureCodeInvalidInput, err)
		}
	}

	result := r.prover.Prove(ctx, backend.Job{
		ID:             runReq.ID,
		Type:           runReq.Type,
		GuestProgramID: [32]byte(req.ProgramVk),
		StartBlock:     startBlock,
		EndBlock:       endBlock,
		Payload:        payload,
	})
	if result.Status != backend.ResultStatusOK {
		return proverFailure(runReq.ID, result)
	}
	return RunResult{
		ResponseBody: newRollupResponse(result, startBlock, r.responseVersion()),
		Status:       RunStatusSuccess,
	}
}

// runAggregation decodes an aggregation request, proves, and shapes the V1
// response. The block range comes from the embedded rollup proofs.
func (r *Runner) runAggregation(ctx context.Context, runReq RunRequest) RunResult {
	req, err := DecodeAggregationRequest(runReq.Body)
	if err != nil {
		return failedRunResult(runReq.ID, FailureCodeInvalidInput, err)
	}

	startBlock := req.RollupProofs[0].StartBlockNumber
	endBlock := req.RollupProofs[len(req.RollupProofs)-1].PublicInputs.EndBlockNumber
	// The embedded proofs carry the guestOutput that dev-mock writes empty, so
	// dev-mock takes the end block from the request metadata.
	if r.mode == backend.ProverModeDevMock {
		var body struct {
			Metadata struct {
				EndBlockNumber *uint64 `json:"endBlockNumber"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(runReq.Body, &body); err != nil {
			return failedRunResult(runReq.ID, FailureCodeInvalidInput, fmt.Errorf("metadata: %w", err))
		}
		if body.Metadata.EndBlockNumber != nil {
			endBlock = *body.Metadata.EndBlockNumber
		}
	}

	// dev-zkvm and dev-partial run the aggregation guest on this input; the
	// other modes get none.
	var payload []byte
	if r.mode == backend.ProverModeDevZkVM || r.mode == backend.ProverModeDevPartial {
		in, err := buildAggregationInput(req)
		if err == nil {
			payload, err = ssz.EncodeAggregationInput(in)
		}
		if err != nil {
			return failedRunResult(runReq.ID, FailureCodeInvalidInput, err)
		}
	}

	result := r.prover.Prove(ctx, backend.Job{
		ID:             runReq.ID,
		Type:           runReq.Type,
		GuestProgramID: [32]byte(req.ProgramVk),
		StartBlock:     startBlock,
		EndBlock:       endBlock,
		Payload:        payload,
	})
	if result.Status != backend.ResultStatusOK {
		return proverFailure(runReq.ID, result)
	}
	return RunResult{
		ResponseBody: newAggregationResponse(result, startBlock, r.responseVersion()),
		Status:       RunStatusSuccess,
	}
}

// runL2ExecutionExtended runs the guest on the extended input (dev-zkvm and
// dev-partial) and shapes the response from the result: the public inputs
// decoded from the guest output and the mode's proof. The guest's end block and
// block count must match the request. With a native runner set, the guest
// output must also equal the native runner's --ssz output byte for byte.
func (r *Runner) runL2ExecutionExtended(ctx context.Context, runReq RunRequest, req *L2ExecutionRequest) RunResult {
	extended := ssz.EncodeExtendedInput(buildExtendedInput(req))
	startBlock := req.Payloads[0].BlockNumber
	endBlock := req.Payloads[len(req.Payloads)-1].BlockNumber

	// Temporary: drop the native runner check once the VM passes the RISC-V
	// compliance tests, or before a second guest version goes live. It runs
	// first, as it is fast and the guest is not.
	var native []byte
	if r.nativeRunnerBin != "" {
		var err error
		if native, err = nativerunner.RunSSZ(ctx, r.nativeRunnerBin, extended); err != nil {
			return failedRunResult(runReq.ID, FailureCodeInternalError, err)
		}
	}

	result := r.prover.Prove(ctx, backend.Job{
		ID:             runReq.ID,
		Type:           runReq.Type,
		GuestProgramID: [32]byte(req.GuestProgramID),
		StartBlock:     startBlock,
		EndBlock:       endBlock,
		Payload:        extended,
	})
	if result.Status != backend.ResultStatusOK {
		return proverFailure(runReq.ID, result)
	}
	if pi := result.PublicInputs; pi.EndBlockNumber != endBlock || pi.BlockCount != uint64(len(req.Payloads)) {
		return failedRunResult(runReq.ID, FailureCodeInternalError, fmt.Errorf(
			"guest public inputs do not match the request: end block %d, block count %d, want %d and %d",
			pi.EndBlockNumber, pi.BlockCount, endBlock, len(req.Payloads)))
	}
	if r.nativeRunnerBin != "" && !bytes.Equal(result.GuestOutput, native) {
		return failedRunResult(runReq.ID, FailureCodeInternalError, fmt.Errorf(
			"native runner check failed: guest output %x != native output %x", result.GuestOutput, native))
	}

	return RunResult{
		ResponseBody: newExecutionResponse(result, startBlock, r.responseVersion()),
		Status:       RunStatusSuccess,
	}
}

// buildExtendedInput assembles the ssz.ExtendedInput from a decoded request.
func buildExtendedInput(req *L2ExecutionRequest) ssz.ExtendedInput {
	payloads := make([]ssz.PayloadInput, len(req.Payloads))
	for i, p := range req.Payloads {
		payloads[i] = ssz.PayloadInput{
			StatelessInputSSZ:  p.FramedSSZ,
			ForcedTransactions: p.ForcedTransactions,
		}
	}
	return ssz.ExtendedInput{
		ParentFtxRollingHash:         req.ParentFtxRollingHash,
		ParentLastProcessedFtxNumber: req.ParentFtxNumber,
		ChainConfig: ssz.ChainConfig{
			L2MessageServiceAddress: req.L2MessageServiceAddress,
			Coinbase:                req.Coinbase,
			ChainID:                 req.ChainID,
			SystemContracts:         req.SystemContracts,
		},
		Payloads: payloads,
	}
}

// buildRollupInput assembles the ssz.RollupInput from a decoded rollup request.
// The guestOutput of an embedded proof must be an l2-execution guest output;
// its public inputs are passed as they are.
func buildRollupInput(req *RollupRequest) (ssz.RollupInput, error) {
	proofs := make([]ssz.L2ExecutionProof, len(req.L2ExecutionProofs))
	for i, p := range req.L2ExecutionProofs {
		proofs[i] = ssz.L2ExecutionProof{
			PublicInputs:     ssz.L2ExecutionPublicInputs(p.PublicInputs),
			StartBlockNumber: p.StartBlockNumber,
			Proof:            p.Proof,
			ProgramVk:        [32]byte(p.ProgramVk),
		}
		if p.GuestOutput != nil {
			pi, err := backend.GuestOutputPublicInputs(p.GuestOutput, backend.ProofTypeL2Execution)
			if err != nil {
				return ssz.RollupInput{}, fmt.Errorf("%s[%d].%s: %w", l2ExecutionProofsKey, i, guestOutputKey, err)
			}
			proofs[i].PublicInputsSSZ = pi
		}
	}
	return ssz.RollupInput{
		ParentDataRollingHash:              req.ParentDataRollingHash,
		ParentSharedBlobCarryOverTailBytes: req.ParentSharedBlobCarryOverTailBytes,
		ChainID:                            req.ChainID,
		Conflations:                        req.Conflations,
		Chunks:                             req.Chunks,
		L2ExecutionProofs:                  proofs,
		ParentBlobDataRollingHash:          req.ParentBlobDataRollingHash,
	}, nil
}

// buildAggregationInput assembles the ssz.AggregationInput from a decoded
// aggregation request. The guestOutput of an embedded proof must be a rollup
// guest output; its public inputs are passed as they are.
func buildAggregationInput(req *AggregationRequest) (ssz.AggregationInput, error) {
	proofs := make([]ssz.RollupProof, len(req.RollupProofs))
	for i, p := range req.RollupProofs {
		proofs[i] = ssz.RollupProof{
			PublicInputs:     ssz.RollupPublicInputs(p.PublicInputs),
			StartBlockNumber: p.StartBlockNumber,
			Proof:            p.Proof,
			ProgramVk:        [32]byte(p.ProgramVk),
		}
		if p.GuestOutput != nil {
			pi, err := backend.GuestOutputPublicInputs(p.GuestOutput, backend.ProofTypeRollup)
			if err != nil {
				return ssz.AggregationInput{}, fmt.Errorf("%s[%d].%s: %w", rollupProofsKey, i, guestOutputKey, err)
			}
			proofs[i].PublicInputsSSZ = pi
		}
	}
	return ssz.AggregationInput{RollupProofs: proofs}, nil
}

// proverFailure maps a non-OK prover result to a failed run. A guestProgramId
// with no guest ELF is a bad request; any other failure is internal.
func proverFailure(id string, result backend.Result) RunResult {
	err := proverErr(result)
	if errors.Is(err, guests.ErrUnknownGuest) {
		return failedRunResult(id, FailureCodeInvalidInput, err)
	}
	return failedRunResult(id, FailureCodeInternalError, err)
}

// proverErr normalizes a non-OK prover result into an error.
func proverErr(result backend.Result) error {
	if result.Err != nil {
		return result.Err
	}
	return fmt.Errorf("prover returned status %s", result.Status)
}

func failedRunResult(id string, code FailureCode, err error) RunResult {
	return RunResult{
		ResponseBody: failureResponse(id, code, err),
		Status:       RunStatusFailed,
		FailureCode:  code,
		Err:          err,
	}
}

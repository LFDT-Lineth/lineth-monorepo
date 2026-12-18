package zig

import (
	"fmt"
	"io"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// CompiledSystem bundles all sub-verifier metadata derived from a single
// wiop.System after the full compiler pipeline has run. Each field covers one
// sub-verifier; fields are zero-valued (empty) when the system has no queries
// of that kind.
type CompiledSystem struct {
	Routing          CoinRouting
	PublicInput      PublicInputSystem
	Vanishing        VanishingSystem
	LogDeriv         LogDerivSystem
	GrandProduct     GrandProductSystem
	RowLimit         RowLimitSystem
	SharedRandomness SharedRandomnessSystem
	E6Check          E6CheckSystem
	// Pcs is the extracted PCS descriptor. Mandatory in the full verifier.verify
	// path (every protocol commits columns); nil only for callers that emit the
	// vanishing/logderiv systems standalone.
	Pcs *PcsSystem
}

// BuildCompiledSystem builds every sub-verifier system a compiled protocol
// needs — coin routing, public-input layout, vanishing, log-derivative,
// grand-product, row-limit, shared-randomness, E6-check and PCS — from sys
// alone. PCS is mandatory in the full verifier.verify path, so this errors if
// sys has no committed batches; callers that legitimately emit the
// vanishing/logderiv systems standalone should call the individual
// Build*System functions instead.
//
// It first fails closed, through AssertAllVerifierActionsHandled, on any
// verifier action of sys that no Zig sub-verifier enforces: each Build*System
// skips the actions it does not handle, so such a check would otherwise be
// silently dropped from the generated verifier.
func BuildCompiledSystem(sys *wiop.System) (CompiledSystem, error) {
	if err := AssertAllVerifierActionsHandled(sys); err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	routing, err := BuildCoinRouting(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	publicInput, err := BuildPublicInputSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	vanishing, err := BuildVanishingSystem(sys, routing)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	logDeriv, err := BuildLogDerivSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	grandProduct, err := BuildGrandProductSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	rowLimit, err := BuildRowLimitSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	sharedRandomness, err := BuildSharedRandomnessSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	e6Check, err := BuildE6CheckSystem(sys)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	pcs, err := BuildPcsSystem(sys, routing)
	if err != nil {
		return CompiledSystem{}, fmt.Errorf("BuildCompiledSystem: %w", err)
	}
	return CompiledSystem{
		Routing:          routing,
		PublicInput:      publicInput,
		Vanishing:        vanishing,
		LogDeriv:         logDeriv,
		GrandProduct:     grandProduct,
		RowLimit:         rowLimit,
		SharedRandomness: sharedRandomness,
		E6Check:          e6Check,
		Pcs:              &pcs,
	}, nil
}

// CompiledSystemOptions configures WriteCompiledSystem.
type CompiledSystemOptions struct {
	// EmitHeader, when true, makes each sub-system writer prepend the import
	// declaration of its Zig module (protocol, field, vanishing,
	// logderivativesum, grandproduct, rowlimit, shared_randomness, e6check, and
	// pcs/fri when WritePcs is set). Set to false when writing multiple systems
	// under a shared file header.
	EmitHeader         bool
	EvalBranchQuota    int
	ProtocolImport     string
	FieldImport        string
	VanishingImport    string
	LogDerivImport     string
	GrandProductImport string
	RowLimitImport     string
	// WritePcs, when true, additionally writes system.Pcs (which must be
	// non-nil) via WritePcsSystem, using PcsImport/FriImport and
	// PcsConstPrefix below. Leave it unset to emit PCS separately, e.g. with a
	// per-scenario ConstPrefix.
	WritePcs       bool
	PcsImport      string
	FriImport      string
	PcsConstPrefix string
	// SharedRandomnessImport is the import path used for the shared-randomness
	// sub-verifier system, emitted unconditionally after the row-limit system.
	SharedRandomnessImport string
	// E6CheckImport is the import path used for the E6-check sub-verifier
	// system, emitted unconditionally after the shared-randomness system.
	E6CheckImport string
}

// WriteCompiledSystem writes every sub-verifier system of a single
// CompiledSystem at the given index: the spec, public-input, vanishing,
// log-derivative, grand-product, row-limit, shared-randomness and E6-check
// systems, then PCS when opts.WritePcs is set. It drives the per-system Write*
// functions from one CompiledSystemOptions, deriving their
// EmitHeader/EmitImport flags from opts.EmitHeader.
//
// It writes declarations only, with no file header and no verifier.Systems
// value, so several indices can share one file; WriteSystem writes a complete
// standalone file for one *wiop.System.
func WriteCompiledSystem(w io.Writer, index int, system CompiledSystem, opts CompiledSystemOptions) error {
	if opts.EvalBranchQuota > 0 {
		if _, err := fmt.Fprintf(w, "comptime { @setEvalBranchQuota(%d); }\n\n", opts.EvalBranchQuota); err != nil {
			return err
		}
	}
	if err := WriteSpec(w, system.Routing, SpecOptions{
		ProtocolImport: opts.ProtocolImport,
		ConstName:      fmt.Sprintf("system_%d_spec", index),
		EmitHeader:     opts.EmitHeader,
	}); err != nil {
		return err
	}
	if err := WritePublicInputSystem(w, system.PublicInput, PublicInputOptions{
		ProtocolImport: opts.ProtocolImport,
		ConstName:      fmt.Sprintf("system_%d_public_input", index),
		EmitHeader:     false,
	}); err != nil {
		return err
	}
	if err := WriteVanishingSystem(w, index, system.Vanishing, VanishingOptions{
		FieldImport:     opts.FieldImport,
		VanishingImport: opts.VanishingImport,
		EmitHeader:      opts.EmitHeader,
	}); err != nil {
		return err
	}
	if err := WriteLogDerivSystem(w, index, system.LogDeriv, LogDerivOptions{
		EmitImport:     opts.EmitHeader,
		LogDerivImport: opts.LogDerivImport,
	}); err != nil {
		return err
	}
	if err := WriteGrandProductSystem(w, index, system.GrandProduct, GrandProductOptions{
		EmitImport:         opts.EmitHeader,
		GrandProductImport: opts.GrandProductImport,
	}); err != nil {
		return err
	}
	if err := WriteRowLimitSystem(w, index, system.RowLimit, RowLimitOptions{
		EmitImport: opts.EmitHeader,
		Import:     opts.RowLimitImport,
	}); err != nil {
		return err
	}
	if err := WriteSharedRandomnessSystem(w, index, system.SharedRandomness, SharedRandomnessOptions{
		EmitImport:             opts.EmitHeader,
		SharedRandomnessImport: opts.SharedRandomnessImport,
	}); err != nil {
		return err
	}
	if err := WriteE6CheckSystem(w, index, system.E6Check, E6CheckOptions{
		EmitImport:    opts.EmitHeader,
		E6CheckImport: opts.E6CheckImport,
	}); err != nil {
		return err
	}
	if !opts.WritePcs {
		return nil
	}
	if system.Pcs == nil {
		return fmt.Errorf("WriteCompiledSystem: opts.WritePcs set but system.Pcs is nil")
	}
	return WritePcsSystem(w, index, *system.Pcs, PcsOptions{
		PcsImport:   opts.PcsImport,
		FriImport:   opts.FriImport,
		ConstPrefix: opts.PcsConstPrefix,
		EmitHeader:  opts.EmitHeader,
	})
}

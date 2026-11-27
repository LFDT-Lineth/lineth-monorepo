package main

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	zigcodegen "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
)

// Emits the runtime PCS opening fixture for verify.zig. The compile-time
// `pcs.System` is emitted separately by `zigcodegen.WritePcsSystemZig`.

// pcsOpeningZigLiteral renders `verifier.PcsOpening{ .proof = ... }`.
//
// No `.entry_claims` field: the verifier reconstructs those claimed
// evaluations itself, from `rounds[*].cells`, via the compiled `pcs.System`'s
// per-column `claim_cells` table (see `verifier.zig`'s `verify`). There is
// nothing left for this fixture to embed for them.
func pcsOpeningZigLiteral(proof fri.OpeningProof) string {
	return "verifier.PcsOpening{ .proof = " + pcsOpeningProofZigLiteral(proof) + " }"
}

// pcsOpeningProofZigLiteral renders a `pcs.OpeningProof{...}` (input_queries +
// fri_proof) using merkle.InputTreeOpening / merkle.Branch / fri.Proof.
func pcsOpeningProofZigLiteral(proof fri.OpeningProof) string {
	var b strings.Builder
	b.WriteString("pcs.OpeningProof{ .input_queries = &.{ ")
	for q, iq := range proof.InputQueries {
		if q > 0 {
			b.WriteString(", ")
		}
		b.WriteString("&.{ ")
		for i, opening := range iq {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(inputTreeOpeningZigLiteral(opening))
		}
		b.WriteString(" }")
	}
	b.WriteString(" }, .input_caps = &.{ ")
	for i, cap := range proof.InputCaps {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(inputCapZigLiteral(cap))
	}
	b.WriteString(" }, .fri_proof = fri.Proof{ ")
	fmt.Fprintf(&b, ".round_roots = &%s, ", commitmentSliceZig(proof.FRIProof.RoundRoots))
	b.WriteString(".round_caps = &.{ ")
	for i, cap := range proof.FRIProof.RoundCaps {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(merkleCapZigLiteral(cap))
	}
	b.WriteString(" }, ")
	fmt.Fprintf(&b, ".final_poly = &%s, ", extArrayLiteral(proof.FRIProof.FinalPoly))
	b.WriteString(".running_queries = &.{ ")
	for q, rq := range proof.FRIProof.RunningQueries {
		if q > 0 {
			b.WriteString(", ")
		}
		b.WriteString("&.{ ")
		for j, layer := range rq {
			if j > 0 {
				b.WriteString(", ")
			}
			branch := layer
			fmt.Fprintf(&b, "merkle.Branch{ .leaf = %s, .siblings = &%s }",
				commitmentValueLiteral(branch.Leaf), commitmentSliceZig(branch.Siblings))
		}
		b.WriteString(" }")
	}
	b.WriteString(" } } }")
	return b.String()
}

func inputCapZigLiteral(cap fri.InputCap) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pcs.InputCap{ .nodes = &%s, .tables = &.{ ", commitmentSliceZig(cap.Nodes))
	for i, table := range cap.Tables {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "pcs.InputCapTable{ .size_log2 = %d, .rows = &.{ ", table.SizeLog2)
		for j, row := range table.Rows {
			if j > 0 {
				b.WriteString(", ")
			}
			b.WriteString(rowOpeningZigLiteral(row))
		}
		b.WriteString(" } }")
	}
	b.WriteString(" } }")
	return b.String()
}

func merkleCapZigLiteral(cap fri.MerkleCap) string {
	var b strings.Builder
	fmt.Fprintf(&b, "merkle.MerkleCap{ .nodes = &%s, .aux = &.{ ", commitmentSliceZig(cap.Nodes))
	for i, aux := range cap.Aux {
		if i > 0 {
			b.WriteString(", ")
		}
		if aux == nil {
			b.WriteString("null")
		} else {
			b.WriteString(commitmentValueLiteral(*aux))
		}
	}
	b.WriteString(" } }")
	return b.String()
}

func inputTreeOpeningZigLiteral(o fri.InputTreeOpening) string {
	var b strings.Builder
	fmt.Fprintf(&b, "merkle.InputTreeOpening{ .siblings = &%s, .leaves = &.{ ", commitmentSliceZig(o.Siblings))
	for i, l := range o.Leaves {
		if i > 0 {
			b.WriteString(", ")
		}
		if l == nil {
			b.WriteString("null")
		} else {
			fmt.Fprintf(&b, "merkle.RowPair{ %s, %s }", rowOpeningZigLiteral(l[0]), rowOpeningZigLiteral(l[1]))
		}
	}
	b.WriteString(" } }")
	return b.String()
}

func rowOpeningZigLiteral(r fri.RowOpening) string {
	return fmt.Sprintf("merkle.RowOpening{ .base = &%s, .ext = &%s }", elemArrayLiteral(r.Base), extArrayLiteral(r.Ext))
}

// commitmentSliceZig renders `[_]commitment.Commitment{ ... }` for Merkle roots
// or siblings.
func commitmentSliceZig(values []field.Octuplet) string {
	if len(values) == 0 {
		return "[_]commitment.Commitment{}"
	}
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = commitmentValueLiteral(v)
	}
	return "[_]commitment.Commitment{ " + strings.Join(parts, ", ") + " }"
}

func extArrayLiteral(values []field.Ext) string {
	if len(values) == 0 {
		return "[_]ext.Ext{}"
	}
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = extValueLiteral(v)
	}
	return "[_]ext.Ext{ " + strings.Join(parts, ", ") + " }"
}

func elemArrayLiteral(values []field.Element) string {
	if len(values) == 0 {
		return "[_]field.Element{}"
	}
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fieldValueLiteral(v)
	}
	return "[_]field.Element{ " + strings.Join(parts, ", ") + " }"
}

// writePcsSystemZig emits the compile-time PCS system for a scenario and
// returns the const name.
func writePcsSystemZig(out *bytes.Buffer, prefix string, sys *zigcodegen.PcsSystem) string {
	constPrefix := prefix + "_pcs_"
	_ = zigcodegen.WritePcsSystemZigWithOptions(out, 0, *sys, zigcodegen.PcsZigOptions{
		PcsImport:   "pcs",
		FriImport:   "fri",
		FieldImport: "field",
		ConstName:   "system",
		ConstPrefix: constPrefix,
		EmitHeader:  false,
	})
	return constPrefix + "system"
}

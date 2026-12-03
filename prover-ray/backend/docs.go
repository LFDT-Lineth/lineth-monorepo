// Package backend wires the prover-ray proving kernel into a job-processing
// backend.
//
// It has two responsibilities:
//
//  1. Setup (once): load RISCV-ZKC.bin, run circuit compiler passes, hold a
//     reusable [Core] ready to prove.
//
//  2. Per-proof: for each [Job], load the guest ELF named by
//     [Job.GuestProgramID], decode the guest input, build the three ZkC input
//     blobs, invoke the shared prove core, and return a serialized [Result].
//
// This package does not own request polling or coordinator JSON parsing;
// callers construct Jobs and pass them to [Core.Prove].
//
// # Status
//
// For L2 execution jobs, the job adapter uses utils/ssz.EncodeExtendedInput to
// turn a coordinator payload into the bytes carried by [Job.Payload].
// [Core.Prove] passes those bytes through [decodePayload], and the guest
// data-section builder adds the guest's length prefix while building the ZkC
// input blobs.
//
// With sharding ([Config.ShardSize]), the shard proofs of a job are reduced to
// one node by a [conglomeration.Merger]: dev-partial uses
// [conglomeration.MockMerger], full [conglomeration.RecursionMerger], with one
// root per [conglomeration.Target]. The final proof of full is the image of the root
// proof for an l2-execution or rollup job, and the PLONK proof of the gnark
// wrapper of the root (package gnarkwrap) for an aggregation job. The modes
// are described in docs/prover-modes.md.
//
// [wiop.Materialize] is not yet wired in [New].
package backend

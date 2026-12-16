//! Wire contract of the rollup-aggregation guest: the input container behind the 0x0006 schema id
//! and the `FinalizationPublicInput` the guest commits to behind the 0x0007 schema id. The decoder
//! accepts only the canonical encoding, and the byte lists alias the decoded buffer.
//!
//! The already-proven rollup proofs the input embeds are core_serde's contract. The output is
//! `publicInputHash(pi) || frame`, `frame = schema_id || SSZ(pi)`.

const std = @import("std");
const core_serde = @import("core_serde");
const ssz = @import("guest_common").ssz;
const zkvm_calls = @import("zkvm_calls");

const Allocator = std.mem.Allocator;
const rollup_proof = core_serde.rollup_proof;

const hash_size: usize = 32;
const schema_id_size: usize = 2;

pub const INPUT_SCHEMA_ID: u16 = 0x0006;
pub const OUTPUT_SCHEMA_ID: u16 = 0x0007;

// List bounds of the wire schema: encoders and decoders reject longer lists.
/// Rollup proofs one aggregation proof verifies.
pub const MAX_ROLLUP_PROOFS_PER_AGGREGATION: usize = 1 << 10;
pub const MAX_L2_L1_ROOTS: usize = 1 << 16;

pub const RollupAggregationInput = struct {
    rollup_proofs: ssz.VariableList(rollup_proof.VerifiableRollupProof, MAX_ROLLUP_PROOFS_PER_AGGREGATION),
};

/// The finalization public input tuple, in wire order.
pub const FinalizationPublicInput = struct {
    end_block_number: u64,
    end_block_timestamp: u64,
    end_l1_l2_bridge_rolling_hash: [32]u8,
    end_l1_l2_bridge_rolling_hash_message_number: u64,
    dynamic_chain_config_hash: [32]u8,
    parent_ftx_rolling_hash: [32]u8,
    parent_ftx_number: u64,
    end_ftx_rolling_hash: [32]u8,
    end_processed_ftx_number: u64,
    parent_data_rolling_hash: [32]u8,
    end_data_rolling_hash: [32]u8,
    parent_block_hash: [32]u8,
    end_block_hash: [32]u8,
    parent_shared_blob_carry_over_tail_bytes: u64,
    final_shared_blob_carry_over_tail_bytes: u64,
    l2_l1_tree_depth: u64,
    l2_l1_roots: ssz.FixedList([32]u8, MAX_L2_L1_ROOTS),
    filtered_addresses: ssz.FixedList([20]u8, rollup_proof.MAX_FILTERED_ADDRESSES),
    program_ids: ssz.FixedList([32]u8, rollup_proof.MAX_PROGRAM_VKS),
    l2_messaging_blocks_offsets: ssz.FixedList(u16, rollup_proof.MAX_MESSAGING_BLOCKS_OFFSETS),
};

/// The input in `data`, the 0x0006 schema id followed by the SSZ container.
pub fn decodeInput(alloc: Allocator, data: []const u8) ssz.FramedDecodeError!RollupAggregationInput {
    return ssz.decodeFramed(RollupAggregationInput, alloc, data, INPUT_SCHEMA_ID);
}

/// The frame `decodeInput` reads.
pub fn encodeInput(alloc: Allocator, input: RollupAggregationInput) ssz.EncodeError![]u8 {
    return ssz.encodeFramed(RollupAggregationInput, alloc, INPUT_SCHEMA_ID, input);
}

/// The keccak256 of the 20 words of `pi`, each 32 bytes: a u64 is big-endian, a hash is itself, a
/// list is the keccak256 of its elements, each element a word (a u16 offset 2 bytes big-endian).
/// In order: parent_block_hash, end_block_hash, end_block_timestamp, end_block_number,
/// end_l1_l2_bridge_rolling_hash, end_l1_l2_bridge_rolling_hash_message_number,
/// parent_ftx_rolling_hash, end_ftx_rolling_hash, parent_ftx_number, end_processed_ftx_number,
/// l2_l1_tree_depth, parent_data_rolling_hash, end_data_rolling_hash,
/// parent_shared_blob_carry_over_tail_bytes, final_shared_blob_carry_over_tail_bytes,
/// l2_l1_roots, dynamic_chain_config_hash, filtered_addresses (each left-padded to a word),
/// program_ids, l2_messaging_blocks_offsets.
pub fn publicInputHash(alloc: Allocator, pi: FinalizationPublicInput) Allocator.Error![hash_size]u8 {
    var words: [20][hash_size]u8 = @splat(@splat(0));
    words[0] = pi.parent_block_hash;
    words[1] = pi.end_block_hash;
    std.mem.writeInt(u64, words[2][24..], pi.end_block_timestamp, .big);
    std.mem.writeInt(u64, words[3][24..], pi.end_block_number, .big);
    words[4] = pi.end_l1_l2_bridge_rolling_hash;
    std.mem.writeInt(u64, words[5][24..], pi.end_l1_l2_bridge_rolling_hash_message_number, .big);
    words[6] = pi.parent_ftx_rolling_hash;
    words[7] = pi.end_ftx_rolling_hash;
    std.mem.writeInt(u64, words[8][24..], pi.parent_ftx_number, .big);
    std.mem.writeInt(u64, words[9][24..], pi.end_processed_ftx_number, .big);
    std.mem.writeInt(u64, words[10][24..], pi.l2_l1_tree_depth, .big);
    words[11] = pi.parent_data_rolling_hash;
    words[12] = pi.end_data_rolling_hash;
    std.mem.writeInt(u64, words[13][24..], pi.parent_shared_blob_carry_over_tail_bytes, .big);
    std.mem.writeInt(u64, words[14][24..], pi.final_shared_blob_carry_over_tail_bytes, .big);
    zkvm_calls.keccak256(std.mem.sliceAsBytes(pi.l2_l1_roots.items), &words[15]);
    words[16] = pi.dynamic_chain_config_hash;

    const padded = try alloc.alloc(u8, pi.filtered_addresses.items.len * hash_size);
    defer alloc.free(padded);
    for (pi.filtered_addresses.items, 0..) |address, i| {
        @memset(padded[i * hash_size ..][0..12], 0);
        padded[i * hash_size + 12 ..][0..20].* = address;
    }
    zkvm_calls.keccak256(padded, &words[17]);

    zkvm_calls.keccak256(std.mem.sliceAsBytes(pi.program_ids.items), &words[18]);

    const offsets = try alloc.alloc(u8, pi.l2_messaging_blocks_offsets.items.len * 2);
    defer alloc.free(offsets);
    for (pi.l2_messaging_blocks_offsets.items, 0..) |offset, i| std.mem.writeInt(u16, offsets[i * 2 ..][0..2], offset, .big);
    zkvm_calls.keccak256(offsets, &words[19]);

    var digest: [hash_size]u8 = undefined;
    zkvm_calls.keccak256(std.mem.asBytes(&words), &digest);
    return digest;
}

/// The 0x0007 output carrying `pi`.
pub fn encodeOutput(alloc: Allocator, pi: FinalizationPublicInput) ssz.EncodeError![]u8 {
    const out = try ssz.encodeFramedAfter(FinalizationPublicInput, alloc, hash_size, OUTPUT_SCHEMA_ID, pi);
    out[0..hash_size].* = try publicInputHash(alloc, pi);
    return out;
}

/// The public inputs of a 0x0007 output; a wrong schema id or a head other than their
/// `publicInputHash` is `error.MalformedFrame`.
pub fn decodeOutput(alloc: Allocator, bytes: []const u8) (error{MalformedFrame} || ssz.DecodeError)!FinalizationPublicInput {
    if (bytes.len < hash_size + schema_id_size) return error.MalformedFrame;
    const pi = try ssz.decodeFramed(FinalizationPublicInput, alloc, bytes[hash_size..], OUTPUT_SCHEMA_ID);
    if (!std.mem.eql(u8, &(try publicInputHash(alloc, pi)), bytes[0..hash_size])) return error.MalformedFrame;
    return pi;
}

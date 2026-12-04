//! `refork_input` — rewrites an extended l2-execution input into one the fork of this build accepts.
//!
//! Each block keeps its transactions, witness and header fields that execution takes as given
//! (number, timestamp, gas limit, base fee, fee recipient). The tool executes it under the guest
//! fork and declares what that execution produced: state root, receipts root, logs bloom, gas used
//! and the block hash of the fork's header. A later block takes the rewritten block before it as
//! its parent. The result is checked with `runL2Execution` before it is written.
//!
//! The witness of a block covers the state its original execution touched, so a block converts
//! when the guest fork's execution stays within that state.

const std = @import("std");
const guest = @import("l2_execution");
const l2_execution = guest.l2_execution;
const l2_execution_ssz = guest.l2_execution_ssz;
const execution = guest.execution;
const block_hash = guest.block_hash;
const stateless_input_encode = @import("support").stateless_input_encode;
const input = @import("zesu_input");
const mpt = @import("zesu_mpt");
const primitives = @import("zesu_primitives");
const ssz_decode = @import("zesu_ssz_decode");
const zesu_allocator = @import("zesu_allocator");

const usage =
    \\usage: refork_input <input.ssz> <output.ssz>
    \\  <input.ssz>   SSZ-encoded, schema-0x0002 extended guest input of any fork
    \\  <output.ssz>  the same blocks as an input of this build's fork
    \\
;

pub fn main(init: std.process.Init) !void {
    const args = try init.minimal.args.toSlice(init.arena.allocator());
    if (args.len != 3) {
        std.debug.print("{s}", .{usage});
        std.process.exit(2);
    }
    // The block access list a header commits to is an output of execution that this tool has no
    // encoder for.
    if (primitives.isEnabledIn(l2_execution.GUEST_SPEC, .amsterdam)) {
        std.debug.print("error: refork_input targets forks before Amsterdam; this build executes {s}\n", .{l2_execution.GUEST_FORK});
        std.process.exit(2);
    }

    var arena = std.heap.ArenaAllocator.init(init.gpa);
    defer arena.deinit();
    const alloc = arena.allocator();

    const raw = try std.Io.Dir.cwd().readFileAlloc(init.io, args[1], alloc, .limited(1 << 30));
    const out = try refork(alloc, try l2_execution_ssz.decodeInput(alloc, raw));
    _ = try l2_execution.runL2Execution(alloc, try l2_execution_ssz.decodeInput(alloc, out));
    try std.Io.Dir.cwd().writeFile(init.io, .{ .sub_path = args[2], .data = out });
}

fn refork(alloc: std.mem.Allocator, in: l2_execution_ssz.L2ExecutionProofPrivateInput) ![]u8 {
    zesu_allocator.set(alloc);

    const blocks = try alloc.alloc(input.StatelessInput, in.payloads.items.len);
    var nodes = std.ArrayListUnmanaged([]const u8).empty;
    for (in.payloads.items, blocks) |payload, *si| {
        si.* = try ssz_decode.decode(alloc, payload.stateless_input_ssz.bytes);
        try nodes.appendSlice(alloc, si.witness.nodes);
    }
    var node_index = try mpt.buildNodeIndex(alloc, nodes.items);
    defer node_index.deinit();

    const system_contracts = l2_execution.zesuSystemContracts(in.chain_config.system_contracts);
    const payloads = try alloc.alloc(l2_execution_ssz.LineaPayloadInput, blocks.len);
    var parent: ?struct { hash: [32]u8, header: []const u8 } = null;
    for (in.payloads.items, blocks, payloads) |original, *si, *payload| {
        si.chain_config.schema_id = @as(u16, stateless_input_encode.GUEST_FORK_BYTE) << 8 | 0x01;
        si.chain_config.fork_name = l2_execution.GUEST_FORK;
        const req = &si.new_payload_request;
        const ep = &req.execution_payload;
        ep.block_access_list = &.{};
        if (parent) |p| {
            ep.parent_hash = p.hash;
            const headers = try alloc.dupe([]const u8, si.witness.headers);
            headers[headers.len - 1] = p.header;
            si.witness.headers = headers;
        }

        const computed = try execution.computeStatelessInputWithLogs(alloc, si.*, l2_execution.GUEST_FORK, system_contracts, &node_index);
        ep.state_root = computed.proof.post_state_root;
        ep.receipts_root = computed.proof.receipts_root;
        ep.logs_bloom = computed.logs_bloom;
        ep.gas_used = computed.total_gas_used;
        ep.blob_gas_used = computed.blob_gas_used;
        const no_block_access_list: [32]u8 = @splat(0);
        ep.block_hash = try block_hash.compute(alloc, req.*, l2_execution.GUEST_SPEC, computed.requests_hash, no_block_access_list);
        parent = .{
            .hash = ep.block_hash,
            .header = try block_hash.encodeHeader(alloc, req.*, l2_execution.GUEST_SPEC, computed.requests_hash, no_block_access_list),
        };

        payload.* = .{
            .stateless_input_ssz = .{ .bytes = try stateless_input_encode.encode(alloc, si.*) },
            .forced_transactions = original.forced_transactions,
        };
    }

    var out = in;
    out.payloads = .{ .items = payloads };
    return l2_execution_ssz.encodeInput(alloc, out);
}

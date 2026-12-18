//! The Linea mainnet window through the real engine: Osaka blocks 27434569-27434718 (2,576
//! transactions) as one l2-execution input, the release asset `-Dmainnet-window` names.

const std = @import("std");
const testing = std.testing;

const l2_execution = @import("l2_execution").l2_execution;
const l2_execution_ssz = @import("l2_execution").l2_execution_ssz;

const WINDOW_INPUT = @embedFile("linea_mainnet_window.ssz");

test "the Linea mainnet window is executed on the Osaka guest" {
    var arena = std.heap.ArenaAllocator.init(testing.allocator);
    defer arena.deinit();
    const alloc = arena.allocator();

    const result = try l2_execution.runL2Execution(alloc, try l2_execution_ssz.decodeInput(alloc, WINDOW_INPUT));
    try testing.expectEqual(@as(u64, 150), result.public_inputs.block_count);
    try testing.expectEqual(@as(u64, 27434718), result.public_inputs.end_block_number);
    var mainnet_hash: [32]u8 = undefined;
    _ = try std.fmt.hexToBytes(&mainnet_hash, "9f4169567e1dbf46f8ad23d4edf665b2c4cd74098d29a2f0b72aefb7a4e7b967");
    try testing.expectEqualSlices(u8, &mainnet_hash, &result.public_inputs.end_block_hash);
}

//! The sample inputs under test/testdata/ through the real engine: one empty block per fork, and
//! three Linea mainnet Osaka blocks.

const std = @import("std");
const testing = std.testing;

const l2_execution = @import("l2_execution").l2_execution;
const l2_execution_ssz = @import("l2_execution").l2_execution_ssz;

const OSAKA_INPUT = @embedFile("testdata/stateless_input.ssz");
const AMSTERDAM_INPUT = @embedFile("testdata/stateless_input_amsterdam.ssz");
const MAINNET_OSAKA_INPUT = @embedFile("testdata/block_osaka_mainnet_27434570_27434572.ssz");

const guest_is_osaka = l2_execution.GUEST_SPEC == .osaka;
const GUEST_FORK_INPUT = if (guest_is_osaka) OSAKA_INPUT else AMSTERDAM_INPUT;
const OTHER_FORK_INPUT = if (guest_is_osaka) AMSTERDAM_INPUT else OSAKA_INPUT;

test "the sample block of the guest fork is executed" {
    var arena = std.heap.ArenaAllocator.init(testing.allocator);
    defer arena.deinit();
    const alloc = arena.allocator();

    const result = try l2_execution.runL2Execution(alloc, try l2_execution_ssz.decodeInput(alloc, GUEST_FORK_INPUT));
    try testing.expectEqual(@as(u64, 1), result.public_inputs.end_block_number);
}

test "the sample block of another fork is rejected" {
    var arena = std.heap.ArenaAllocator.init(testing.allocator);
    defer arena.deinit();
    const alloc = arena.allocator();

    try testing.expectError(
        error.UnsupportedFork,
        l2_execution.runL2Execution(alloc, try l2_execution_ssz.decodeInput(alloc, OTHER_FORK_INPUT)),
    );
}

test "three Linea mainnet blocks are executed on the Osaka guest" {
    if (!guest_is_osaka) return error.SkipZigTest;
    var arena = std.heap.ArenaAllocator.init(testing.allocator);
    defer arena.deinit();
    const alloc = arena.allocator();

    const result = try l2_execution.runL2Execution(alloc, try l2_execution_ssz.decodeInput(alloc, MAINNET_OSAKA_INPUT));
    try testing.expectEqual(@as(u64, 27434572), result.public_inputs.end_block_number);
    var mainnet_hash: [32]u8 = undefined;
    _ = try std.fmt.hexToBytes(&mainnet_hash, "f9afb3e167e0665d11a70d057f50607ed58f179ef0c928821e2be7025be79a87");
    try testing.expectEqualSlices(u8, &mainnet_hash, &result.public_inputs.end_block_hash);
}

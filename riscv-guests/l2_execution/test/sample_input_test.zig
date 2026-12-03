//! The sample inputs under test/testdata/, one empty block per fork, through the real engine.

const std = @import("std");
const testing = std.testing;

const l2_execution = @import("l2_execution").l2_execution;
const l2_execution_ssz = @import("l2_execution").l2_execution_ssz;

const OSAKA_INPUT = @embedFile("testdata/stateless_input.ssz");
const AMSTERDAM_INPUT = @embedFile("testdata/stateless_input_amsterdam.ssz");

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

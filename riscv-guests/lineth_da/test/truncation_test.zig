const std = @import("std");

const lineth_da = @import("lineth_da");

const truncation = lineth_da.encoding.truncation;
const TruncatedBlock = truncation.TruncatedBlock;

const gpa = std.testing.allocator;

const transactions = [_][]const u8{ "first transaction", "second transaction" };
const froms = [_]truncation.Address{ @splat(0x11), @splat(0x22) };

fn block(timestamp: u64, transaction_count: usize) TruncatedBlock {
    return .{
        .timestamp = timestamp,
        .block_hash = @splat(@truncate(timestamp)),
        .parent_hash = @splat(0),
        .prev_randao = @splat(0x5a),
        .transactions = transactions[0..transaction_count],
        .froms = froms[0..transaction_count],
    };
}

fn encode(blocks: []const TruncatedBlock) ![]u8 {
    var scratch = std.heap.ArenaAllocator.init(gpa);
    defer scratch.deinit();
    return truncation.encodeBlocks(gpa, scratch.allocator(), blocks);
}

test "a payload splits into the encodings of its blocks" {
    const blocks = [_]TruncatedBlock{ block(100, 2), block(101, 0), block(102, 1) };
    const payload = try encode(&blocks);
    defer gpa.free(payload);

    const split = try truncation.payloadBlocks(gpa, payload);
    defer gpa.free(split);
    try std.testing.expectEqual(blocks.len, split.len);
    for (blocks, split) |expected, actual| {
        const one = try encode(&.{expected});
        defer gpa.free(one);
        const header_len: usize = if (one[0] <= 0xf7) 1 else 1 + (one[0] - 0xf7);
        try std.testing.expectEqualSlices(u8, one[header_len..], actual);
    }
}

test "a payload without blocks has no block" {
    const split = try truncation.payloadBlocks(gpa, &.{0xc0});
    defer gpa.free(split);
    try std.testing.expectEqual(0, split.len);
}

test "a payload that is not exactly one list of lists is malformed" {
    const blocks = [_]TruncatedBlock{block(7, 2)};
    const payload = try encode(&blocks);
    defer gpa.free(payload);
    const trailing = try std.mem.concat(gpa, u8, &.{ payload, &.{0x80} });
    defer gpa.free(trailing);
    const two_lists = try std.mem.concat(gpa, u8, &.{ payload, payload });
    defer gpa.free(two_lists);

    const malformed = [_][]const u8{ trailing, two_lists, payload[0 .. payload.len - 1], payload[0..1], &.{0x80}, &.{0x07}, &.{ 0xc1, 0x80 }, &.{ 0xc2, 0xc0, 0x07 }, "payload", &.{} };
    for (malformed) |bytes| {
        try std.testing.expectError(error.MalformedPayload, truncation.payloadBlocks(gpa, bytes));
    }
}

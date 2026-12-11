const std = @import("std");

const lineth_da = @import("lineth_da");

const chunk_layout = lineth_da.encoding.chunk_layout;
const full = lineth_da.encoding.blob_payload.payload_capacity;

const gpa = std.testing.allocator;

const Contribution = struct { chunk_layout.Kind, usize };

/// Chunks whose bytes count up, so a range's start identifies the stream offset.
fn joinedOf(contributions: []const Contribution) !chunk_layout.Joined {
    var capacity: usize = 0;
    for (contributions) |contribution| capacity += contribution[1];
    var joined = try chunk_layout.Joined.init(gpa, capacity, contributions.len);
    errdefer joined.deinit(gpa);
    const bytes = try gpa.alloc(u8, capacity);
    defer gpa.free(bytes);
    for (bytes, 0..) |*byte, offset| byte.* = @truncate(offset);
    var start: usize = 0;
    for (contributions) |contribution| {
        joined.append(contribution[0], bytes[start..][0..contribution[1]]);
        start += contribution[1];
    }
    return joined;
}

test "contributions join in order and a zero tail keeps every byte" {
    var joined = try joinedOf(&.{ .{ .blob, full }, .{ .calldata, 10 }, .{ .calldata, 5 } });
    defer joined.deinit(gpa);

    const layout = try joined.range(0, null);
    try std.testing.expectEqual(full + 15, layout.bytes.len);
    try std.testing.expectEqual(0, layout.parent_tail);
    try std.testing.expectEqual(full, layout.chunkLen(0));
    try std.testing.expectEqual(10, layout.chunkLen(1));
    try std.testing.expectEqual(5, layout.chunkLen(2));
    try std.testing.expectEqual(@as(u8, @truncate(full)), layout.bytes[full]);
}

test "a partial blob followed by a blob is rejected with its index" {
    var joined = try joinedOf(&.{ .{ .blob, full }, .{ .blob, full - 1 }, .{ .blob, 7 } });
    defer joined.deinit(gpa);

    var rejected: usize = undefined;
    try std.testing.expectError(error.PartialBlobBeforeBlob, joined.range(0, &rejected));
    try std.testing.expectEqual(1, rejected);
    try std.testing.expectError(error.PartialBlobBeforeBlob, joined.range(0, null));
}

test "a partial last blob, a partial blob before calldata and partial calldata before a blob are laid out" {
    var last = try joinedOf(&.{ .{ .blob, full }, .{ .blob, 7 } });
    defer last.deinit(gpa);
    try std.testing.expectEqual(full + 7, (try last.range(0, null)).bytes.len);

    var before_calldata = try joinedOf(&.{ .{ .blob, 7 }, .{ .calldata, 3 } });
    defer before_calldata.deinit(gpa);
    try std.testing.expectEqual(10, (try before_calldata.range(0, null)).bytes.len);

    var calldata_first = try joinedOf(&.{ .{ .calldata, 3 }, .{ .blob, full } });
    defer calldata_first.deinit(gpa);
    try std.testing.expectEqual(full + 3, (try calldata_first.range(0, null)).bytes.len);
}

test "a positive tail starts the range at the last bytes of the first chunk" {
    var joined = try joinedOf(&.{ .{ .blob, full }, .{ .blob, 9 } });
    defer joined.deinit(gpa);

    const layout = try joined.range(100, null);
    try std.testing.expectEqual(109, layout.bytes.len);
    try std.testing.expectEqual(100, layout.parent_tail);
    try std.testing.expectEqual(100, layout.chunkLen(0));
    try std.testing.expectEqual(9, layout.chunkLen(1));
    try std.testing.expectEqual(@as(u8, @truncate(full - 100)), layout.bytes[0]);
}

test "a tail as long as the first blob's contribution, or any tail after calldata, is rejected" {
    var blob = try joinedOf(&.{ .{ .blob, 50 } });
    defer blob.deinit(gpa);
    try std.testing.expectEqual(49, (try blob.range(49, null)).parent_tail);
    try std.testing.expectError(error.InvalidParentCarryOverTail, blob.range(50, null));

    var calldata = try joinedOf(&.{ .{ .calldata, 50 }, .{ .blob, 1 } });
    defer calldata.deinit(gpa);
    try std.testing.expectError(error.InvalidParentCarryOverTail, calldata.range(1, null));
}

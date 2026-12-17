const std = @import("std");

const lineth_da = @import("lineth_da");
const support = @import("support");

const segment = lineth_da.encoding.segment;
const lengthPrefixed = support.da_stream.lengthPrefixed;

const gpa = std.testing.allocator;

test "segments are read from the front of a range, one frame after the other" {
    const first = try lengthPrefixed(gpa, "first frame");
    defer gpa.free(first);
    const second = try lengthPrefixed(gpa, "x");
    defer gpa.free(second);
    const stream = try std.mem.concat(gpa, u8, &.{ first, second });
    defer gpa.free(stream);

    var range: []const u8 = stream;
    try std.testing.expectEqualStrings("first frame", try segment.next(&range));
    try std.testing.expectEqual(second.len, range.len);
    try std.testing.expectEqualStrings("x", try segment.next(&range));
    try std.testing.expectEqual(0, range.len);
    try std.testing.expectError(error.MissingSegmentLength, segment.next(&range));
}

test "a frame is encoded as the length-prefixed segment and read back" {
    const frame = "some frame bytes";
    const encoded = try segment.encode(gpa, frame);
    defer gpa.free(encoded);
    const expected = try lengthPrefixed(gpa, frame);
    defer gpa.free(expected);
    try std.testing.expectEqualSlices(u8, expected, encoded);

    var range: []const u8 = encoded;
    try std.testing.expectEqualStrings(frame, try segment.next(&range));
    try std.testing.expectEqual(0, range.len);
}

test "fewer bytes than a length prefix hold no segment" {
    const bytes = [_]u8{ 0, 0, 0 };
    for (0..bytes.len + 1) |len| {
        var range: []const u8 = bytes[0..len];
        try std.testing.expectError(error.MissingSegmentLength, segment.next(&range));
        try std.testing.expectEqual(len, range.len);
    }
}

test "a length that is zero or reaches past the range is rejected, and one that ends at the range is read" {
    const exact = try lengthPrefixed(gpa, "frame");
    defer gpa.free(exact);
    var range: []const u8 = exact;
    try std.testing.expectEqualStrings("frame", try segment.next(&range));

    var past: []const u8 = exact[0 .. exact.len - 1];
    try std.testing.expectError(error.InvalidSegmentLength, segment.next(&past));
    try std.testing.expectEqual(exact.len - 1, past.len);

    var zero: []const u8 = &.{ 0, 0, 0, 0, 1, 2 };
    try std.testing.expectError(error.InvalidSegmentLength, segment.next(&zero));

    var huge: []const u8 = &.{ 0xff, 0xff, 0xff, 0xff, 1, 2 };
    try std.testing.expectError(error.InvalidSegmentLength, segment.next(&huge));
}

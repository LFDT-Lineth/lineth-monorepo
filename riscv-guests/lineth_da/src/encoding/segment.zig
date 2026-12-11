//! The segments of the DA stream: `[4-byte big-endian length][zstd frame]`, one per conflation.

const std = @import("std");

const Allocator = std.mem.Allocator;

/// The bytes of a segment that state its frame's length.
pub const prefix_len = 4;

/// The longest frame whose segment length fits the four-byte prefix.
pub const max_frame_len = std.math.maxInt(u32) - prefix_len;

pub const Error = error{
    /// Fewer than `prefix_len` bytes remain for a length.
    MissingSegmentLength,
    /// The length is zero or reaches past the end of the range.
    InvalidSegmentLength,
};

/// The frame of the segment at the front of `range`, which `range` then starts behind.
pub fn next(range: *[]const u8) Error![]const u8 {
    if (range.len < prefix_len) return error.MissingSegmentLength;
    const length = std.mem.readInt(u32, range.*[0..prefix_len], .big);
    if (length == 0 or length > range.len - prefix_len) return error.InvalidSegmentLength;
    const frame = range.*[prefix_len..][0..length];
    range.* = range.*[prefix_len + length ..];
    return frame;
}

/// The segment of `frame`: its length prefix, then the frame, allocated from `allocator`.
pub fn encode(allocator: Allocator, frame: []const u8) Allocator.Error![]u8 {
    std.debug.assert(frame.len <= max_frame_len);
    const segment = try allocator.alloc(u8, prefix_len + frame.len);
    std.mem.writeInt(u32, segment[0..prefix_len], @intCast(frame.len), .big);
    @memcpy(segment[prefix_len..], frame);
    return segment;
}

//! The DA stream across its chunks: what each chunk contributes, joined in order, and the range of
//! the stream that starts at the parent's carry-over tail.

const std = @import("std");

const blob_payload = @import("blob_payload.zig");

const Allocator = std.mem.Allocator;

pub const Kind = enum { blob, calldata };

pub const Error = error{
    /// A blob followed by another blob holds less than a full payload.
    PartialBlobBeforeBlob,
    /// A positive parent carry-over tail with a calldata first chunk, or at least as long as the
    /// first blob's payload.
    InvalidParentCarryOverTail,
};

/// The contributions of the chunks, back to back in `bytes`.
pub const Joined = struct {
    bytes: []u8,
    len: usize,
    lens: []usize,
    count: usize,
    first_kind: Kind,
    previous_kind: Kind,
    /// The first blob that is followed by a blob and holds less than a full payload.
    partial_blob: ?usize,

    /// Room for `chunk_count` chunks that contribute at most `capacity` bytes in all.
    pub fn init(allocator: Allocator, capacity: usize, chunk_count: usize) Allocator.Error!Joined {
        const bytes = try allocator.alloc(u8, capacity);
        errdefer allocator.free(bytes);
        const lens = try allocator.alloc(usize, chunk_count);
        return .{
            .bytes = bytes,
            .len = 0,
            .lens = lens,
            .count = 0,
            .first_kind = undefined,
            .previous_kind = undefined,
            .partial_blob = null,
        };
    }

    /// Frees in reverse order of allocation, which a bump allocator reclaims.
    pub fn deinit(self: Joined, allocator: Allocator) void {
        allocator.free(self.lens);
        allocator.free(self.bytes);
    }

    /// Appends what the next chunk contributes.
    pub fn append(self: *Joined, kind: Kind, contribution: []const u8) void {
        std.debug.assert(self.count < self.lens.len);
        std.debug.assert(contribution.len <= self.bytes.len - self.len);
        if (self.count == 0) {
            self.first_kind = kind;
        } else if (self.partial_blob == null and self.previous_kind == .blob and kind == .blob and
            self.lens[self.count - 1] != blob_payload.payload_capacity)
        {
            self.partial_blob = self.count - 1;
        }
        @memcpy(self.bytes[self.len..][0..contribution.len], contribution);
        self.len += contribution.len;
        self.lens[self.count] = contribution.len;
        self.previous_kind = kind;
        self.count += 1;
    }

    /// The range of the joined stream that starts at the last `parent_tail` bytes of the first
    /// chunk, or at its first byte for zero. Every blob followed by a blob has to hold
    /// `blob_payload.payload_capacity` bytes, else `PartialBlobBeforeBlob` and, when
    /// `rejected_chunk` is given, the index of that blob is written to it; a positive tail needs a
    /// blob as the first chunk, with a longer contribution, else `InvalidParentCarryOverTail`.
    /// Requires at least one chunk.
    pub fn range(self: *const Joined, parent_tail: u64, rejected_chunk: ?*usize) Error!Range {
        std.debug.assert(self.count > 0);
        if (self.partial_blob) |index| {
            if (rejected_chunk) |rejected| rejected.* = index;
            return error.PartialBlobBeforeBlob;
        }

        const lens = self.lens[0..self.count];
        const stream = self.bytes[0..self.len];
        if (parent_tail == 0) return .{ .bytes = stream, .parent_tail = 0, .lens = lens };
        if (self.first_kind == .calldata or parent_tail >= lens[0]) return error.InvalidParentCarryOverTail;
        const tail: usize = @intCast(parent_tail);
        return .{ .bytes = stream[lens[0] - tail ..], .parent_tail = tail, .lens = lens };
    }
};

pub const Range = struct {
    /// The stream bytes from the start of the range to the end of the last chunk.
    bytes: []const u8,
    /// The bytes of the first chunk inside the range when the range starts at a tail, else zero.
    parent_tail: usize,
    /// The bytes each chunk contributes to the stream.
    lens: []const usize,

    /// The bytes chunk `index` contributes to the range: the tail for the first chunk of a range
    /// that starts at one.
    pub fn chunkLen(self: Range, index: usize) usize {
        return if (index == 0 and self.parent_tail > 0) self.parent_tail else self.lens[index];
    }
};

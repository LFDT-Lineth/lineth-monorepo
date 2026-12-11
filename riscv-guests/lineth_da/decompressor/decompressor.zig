//! The decompressor of DA blobs: the segments `[4-byte big-endian nonzero length][zstd frame]` that
//! a range of blobs carries, decompressed into the blocks of their conflations. A range starts at
//! the last bytes of its first blob's payload when the previous range ended inside that blob, and
//! ends before the last bytes of the stream when the next range starts inside the last blob; the
//! segments tile it exactly. The decompressor checks the layout of the blobs and the frames; their
//! KZG commitments and hashes are the caller's to check.
//!
//! One thread at a time may use a decompressor.

const std = @import("std");

const lineth_da = @import("lineth_da");

const blob_payload = lineth_da.encoding.blob_payload;
const chunk_layout = lineth_da.encoding.chunk_layout;
const segment = lineth_da.encoding.segment;
const truncation = lineth_da.encoding.truncation;
const zstd_decoder = lineth_da.zstd_decoder;
const Allocator = std.mem.Allocator;

pub const blob_len = blob_payload.blob_len;

pub const InitError = zstd_decoder.InitError;

pub const Error = segment.Error || chunk_layout.Error || error{
    OutOfMemory,
    /// No blobs to decompress.
    NoBlobs,
    /// A blob is not the canonical packing of a payload.
    NonCanonicalBlob,
    /// A final carry-over tail that is not shorter than the bytes the last blob contributes to the
    /// range.
    InvalidFinalCarryOverTail,
    /// A segment's bytes are other than one frame that declares its content size, names the
    /// dictionary and is within the decoder's limits.
    InvalidFrame,
    /// A frame decompresses to bytes other than one RLP list of lists.
    InvalidPayload,
};

/// Where `decompress` rejected the blobs.
pub const Rejection = struct {
    /// The blob of `NonCanonicalBlob` and `PartialBlobBeforeBlob`, or the segment, counted from the
    /// start of the range, of `MissingSegmentLength`, `InvalidSegmentLength`, `InvalidFrame` and
    /// `InvalidPayload`.
    index: usize,
    /// Why the decoder rejected the frame of `InvalidFrame`.
    frame_error: ?zstd_decoder.FrameError = null,
};

/// Block encodings back to back in `rlps`, the block `i` taking `lens[i]` bytes.
pub const Blocks = struct {
    rlps: []u8,
    lens: []usize,

    pub fn deinit(self: Blocks, allocator: Allocator) void {
        allocator.free(self.rlps);
        allocator.free(self.lens);
    }
};

pub const Decompressor = struct {
    allocator: Allocator,
    dictionary: []u8,
    decoder: zstd_decoder.Decoder,

    /// Copies `dictionary`.
    pub fn init(allocator: Allocator, dictionary: []const u8) InitError!Decompressor {
        const copy = try allocator.dupe(u8, dictionary);
        errdefer allocator.free(copy);
        const decoder = try zstd_decoder.Decoder.init(allocator, copy);
        return .{ .allocator = allocator, .dictionary = copy, .decoder = decoder };
    }

    pub fn deinit(self: Decompressor) void {
        self.decoder.deinit();
        self.allocator.free(self.dictionary);
    }

    /// The blocks of the conflations whose segments `blobs` carry, in order, each as the RLP list
    /// `[timestamp, blockHash, prevRandao, [transaction…], [from…]]`, allocated from the
    /// decompressor's allocator, which the caller owns.
    /// The range of segments starts at the last `parent_shared_blob_carry_over_tail_bytes` bytes of
    /// the first blob's payload, or at its first byte for zero, and ends
    /// `final_shared_blob_carry_over_tail_bytes` bytes before the end of the stream, a tail shorter
    /// than the bytes the last blob contributes to the range. A rejection is reported in
    /// `rejection` along with the errors that name an index.
    pub fn decompress(
        self: *Decompressor,
        blobs: []const [blob_len]u8,
        parent_shared_blob_carry_over_tail_bytes: u32,
        final_shared_blob_carry_over_tail_bytes: u32,
        rejection: ?*Rejection,
    ) Error!Blocks {
        if (blobs.len == 0) return error.NoBlobs;

        var arena_state = std.heap.ArenaAllocator.init(self.allocator);
        defer arena_state.deinit();
        const arena = arena_state.allocator();

        var joined = try chunk_layout.Joined.init(arena, blobs.len * blob_payload.payload_capacity, blobs.len);
        const unpacked = try arena.create([blob_payload.stream_len]u8);
        for (blobs, 0..) |*blob, blob_index| {
            joined.append(.blob, blob_payload.unpack(blob, unpacked) catch return reject(rejection, error.NonCanonicalBlob, blob_index, null));
        }
        var rejected_blob: usize = undefined;
        const layout = joined.range(parent_shared_blob_carry_over_tail_bytes, &rejected_blob) catch |err| return switch (err) {
            error.PartialBlobBeforeBlob => reject(rejection, err, rejected_blob, null),
            error.InvalidParentCarryOverTail => err,
        };
        if (final_shared_blob_carry_over_tail_bytes >= layout.chunkLen(blobs.len - 1)) return error.InvalidFinalCarryOverTail;
        var range = layout.bytes[0 .. layout.bytes.len - final_shared_blob_carry_over_tail_bytes];

        var block_rlps: std.ArrayList([]const u8) = .empty;
        var total_len: usize = 0;
        var segment_index: usize = 0;
        while (range.len > 0) : (segment_index += 1) {
            const frame = segment.next(&range) catch |err| return reject(rejection, err, segment_index, null);

            const content_size = zstd_decoder.contentSize(frame) catch |err| return reject(rejection, error.InvalidFrame, segment_index, err);
            const payload = try arena.alloc(u8, std.math.cast(usize, content_size) orelse return reject(rejection, error.InvalidFrame, segment_index, null));
            self.decoder.decompress(frame, payload) catch |err| return reject(rejection, error.InvalidFrame, segment_index, err);
            const payload_blocks = truncation.payloadBlocks(arena, payload) catch |err| switch (err) {
                error.OutOfMemory => return error.OutOfMemory,
                error.MalformedPayload => return reject(rejection, error.InvalidPayload, segment_index, null),
            };
            try block_rlps.appendSlice(arena, payload_blocks);
            for (payload_blocks) |block_rlp| total_len += block_rlp.len;
        }

        const rlps = try self.allocator.alloc(u8, total_len);
        errdefer self.allocator.free(rlps);
        const lens = try self.allocator.alloc(usize, block_rlps.items.len);
        errdefer self.allocator.free(lens);
        var offset: usize = 0;
        for (block_rlps.items, lens) |block_rlp, *len| {
            @memcpy(rlps[offset..][0..block_rlp.len], block_rlp);
            offset += block_rlp.len;
            len.* = block_rlp.len;
        }
        return .{ .rlps = rlps, .lens = lens };
    }

    fn reject(rejection: ?*Rejection, err: Error, index: usize, frame_error: ?zstd_decoder.FrameError) Error {
        if (rejection) |r| r.* = .{ .index = index, .frame_error = frame_error };
        return err;
    }
};

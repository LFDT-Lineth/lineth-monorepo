//! Compression of a conflation's canonical payload into the one zstd frame form the decoder
//! accepts, over the libzstd the decoder is built from: libzstd's highest level with long-distance
//! matching, in one pass, so the header declares the content size, with the dictionary ID in the
//! header and no content checksum. At that level libzstd's window covers a payload of up to 2^27
//! bytes, which makes the frame single-segment: its window is its content size. `compress` checks
//! the frame header for it and refuses a payload beyond the window. Native targets build the
//! encoder; the guest build holds the decoder alone. Like the decoder, it allocates through the Zig
//! allocator it is given (libzstd's `ZSTD_customMem`).

const std = @import("std");

const c = @import("zstd_c");
const zstd_memory = @import("zstd_memory");

const Allocator = std.mem.Allocator;

pub const Error = error{
    OutOfMemory,
    /// The dictionary is not a well-formed zstd dictionary, or declares no ID, which a frame could
    /// not carry.
    InvalidDictionary,
    /// The payload outgrows libzstd's window at its highest level, so its frame would carry a
    /// window descriptor.
    PayloadTooLarge,
    /// libzstd reported a failure other than an exhausted allocator.
    CompressionFailed,
};

/// RFC 8878 `Single_Segment_flag`: bit 5 of the frame header descriptor, the byte after the magic
/// number.
const single_segment_flag: u8 = 1 << 5;

/// Compresses payloads against one dictionary. Every `compress` has its own libzstd context, loads
/// the dictionary into it and only reads the dictionary, so any number of threads may compress with
/// one encoder.
pub const Encoder = struct {
    dictionary: []const u8,

    /// The encoder borrows `dictionary` for its whole lifetime. `allocator` serves one empty frame,
    /// which loads the whole dictionary, entropy tables included.
    pub fn init(allocator: Allocator, dictionary: []const u8) Error!Encoder {
        if (c.ZSTD_getDictID_fromDict(dictionary.ptr, dictionary.len) == 0) return error.InvalidDictionary;
        const encoder: Encoder = .{ .dictionary = dictionary };
        allocator.free(try encoder.compress(allocator, &.{}));
        return encoder;
    }

    /// Compresses `payload` into one frame, allocated from `allocator`, which the caller owns. The
    /// libzstd context of the call allocates from `allocator` too and is gone when the call returns.
    pub fn compress(self: Encoder, allocator: Allocator, payload: []const u8) Error![]u8 {
        var memory: zstd_memory.Memory = .{ .allocator = allocator };
        const cctx = c.ZSTD_createCCtx_advanced(memory.hooks()) orelse return error.OutOfMemory;
        defer _ = c.ZSTD_freeCCtx(cctx);
        try check(c.ZSTD_CCtx_setParameter(cctx, c.ZSTD_c_compressionLevel, c.ZSTD_maxCLevel()));
        try check(c.ZSTD_CCtx_setParameter(cctx, c.ZSTD_c_enableLongDistanceMatching, 1));
        try check(c.ZSTD_CCtx_setParameter(cctx, c.ZSTD_c_contentSizeFlag, 1));
        try check(c.ZSTD_CCtx_setParameter(cctx, c.ZSTD_c_checksumFlag, 0));
        try check(c.ZSTD_CCtx_setParameter(cctx, c.ZSTD_c_dictIDFlag, 1));
        // As a prefix, the dictionary loads into tables libzstd sizes for the level, the payload and
        // the dictionary together; a digested `ZSTD_CDict` imposes its own, sized for a small input.
        try check(c.ZSTD_CCtx_refPrefix_advanced(cctx, self.dictionary.ptr, self.dictionary.len, c.ZSTD_dct_fullDict));

        const out = try allocator.alloc(u8, c.ZSTD_compressBound(payload.len));
        errdefer allocator.free(out);
        const len = c.ZSTD_compress2(cctx, out.ptr, out.len, payload.ptr, payload.len);
        try check(len);
        if (out[4] & single_segment_flag == 0) return error.PayloadTooLarge;
        return allocator.realloc(out, len);
    }
};

fn check(code: usize) Error!void {
    if (c.ZSTD_isError(code) == 0) return;
    return switch (c.ZSTD_getErrorCode(code)) {
        c.ZSTD_error_memory_allocation => error.OutOfMemory,
        c.ZSTD_error_dictionary_corrupted, c.ZSTD_error_dictionary_wrong => error.InvalidDictionary,
        else => error.CompressionFailed,
    };
}

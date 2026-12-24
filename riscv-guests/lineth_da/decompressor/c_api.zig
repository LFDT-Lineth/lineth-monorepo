//! The C ABI of the decompressor library, declared in `include/lineth_da_decompressor.h`. Each call
//! reports its failure as a status and, into the caller's buffer, a NUL-terminated message.

const std = @import("std");

const c_export = @import("c_export");
const decompressor = @import("decompressor.zig");

const allocator = std.heap.c_allocator;
const Report = c_export.Report(Status);
const bytesOf = c_export.bytesOf;

pub const Status = enum(c_int) {
    ok = 0,
    invalid_argument,
    invalid_dictionary,
    invalid_stream,
    out_of_memory,
    limit_exceeded,
};

/// The version of the ABI that `include/lineth_da_decompressor.h` declares.
pub const abi_version: u32 = 1;

pub const Decompressor = opaque {};

pub const Decompressed = extern struct {
    block_rlps: ?[*]u8,
    block_rlps_len: usize,
    block_rlp_lens: ?[*]usize,
    block_count: usize,
};

fn decompressorOf(handle: ?*Decompressor) ?*decompressor.Decompressor {
    return @ptrCast(@alignCast(handle));
}

pub export fn lineth_da_decompressor_abi_version() u32 {
    return abi_version;
}

pub export fn lineth_da_decompressor_new(
    dictionary: ?[*]const u8,
    dictionary_len: usize,
    max_frame_content_bytes: u64,
    max_decompressed_bytes: u64,
    out: ?*?*Decompressor,
    err: ?[*]u8,
    err_cap: usize,
) Status {
    const report: Report = .{ .buffer = err, .capacity = err_cap };
    const handle = out orelse return report.fail(.invalid_argument, "out is NULL", .{});
    handle.* = null;
    const bytes = bytesOf(dictionary, dictionary_len) orelse return report.fail(.invalid_argument, "dictionary is NULL", .{});

    const state = allocator.create(decompressor.Decompressor) catch return report.fail(.out_of_memory, "out of memory", .{});
    state.* = decompressor.Decompressor.init(allocator, bytes, .{
        .max_frame_content_bytes = max_frame_content_bytes,
        .max_decompressed_bytes = max_decompressed_bytes,
    }) catch |e| {
        allocator.destroy(state);
        return switch (e) {
            error.OutOfMemory => report.fail(.out_of_memory, "out of memory", .{}),
            error.InvalidDictionary => report.fail(.invalid_dictionary, "not a zstd dictionary that declares an ID", .{}),
            error.InvalidLimits => report.fail(.invalid_argument, "each limit has to be from 1 to {d}", .{decompressor.max_limit}),
        };
    };
    handle.* = @ptrCast(state);
    return report.ok();
}

pub export fn lineth_da_decompressor_free(handle: ?*Decompressor) void {
    const state = decompressorOf(handle) orelse return;
    state.deinit();
    allocator.destroy(state);
}

pub export fn lineth_da_decompress(
    handle: ?*Decompressor,
    blobs: ?[*]const u8,
    blob_count: usize,
    parent_shared_blob_carry_over_tail_bytes: u32,
    final_shared_blob_carry_over_tail_bytes: u32,
    out: ?*Decompressed,
    err: ?[*]u8,
    err_cap: usize,
) Status {
    const report: Report = .{ .buffer = err, .capacity = err_cap };
    const result = out orelse return report.fail(.invalid_argument, "out is NULL", .{});
    result.* = std.mem.zeroes(Decompressed);
    const state = decompressorOf(handle) orelse return report.fail(.invalid_argument, "decompressor is NULL", .{});
    const packed_blobs: []const [decompressor.blob_len]u8 = if (blob_count == 0)
        &.{}
    else
        @as([*]const [decompressor.blob_len]u8, @ptrCast(blobs orelse return report.fail(.invalid_argument, "blobs is NULL", .{})))[0..blob_count];

    var rejection: decompressor.Rejection = undefined;
    const decompressed = state.decompress(packed_blobs, parent_shared_blob_carry_over_tail_bytes, final_shared_blob_carry_over_tail_bytes, &rejection) catch |e| return switch (e) {
        error.NoBlobs => report.fail(.invalid_argument, "no blobs", .{}),
        error.OutOfMemory => report.fail(.out_of_memory, "out of memory", .{}),
        error.NonCanonicalBlob => report.fail(.invalid_stream, "blob {d} is not the canonical packing of a payload", .{rejection.index}),
        error.PartialBlobBeforeBlob => report.fail(.invalid_stream, "blob {d} is followed by another blob and holds less than a full payload", .{rejection.index}),
        error.InvalidParentCarryOverTail => report.fail(.invalid_stream, "the parent carry-over tail is not shorter than the payload of the first blob", .{}),
        error.InvalidFinalCarryOverTail => report.fail(.invalid_stream, "the final carry-over tail is not shorter than the bytes of the last blob in the range", .{}),
        error.MissingSegmentLength => report.fail(.invalid_stream, "fewer than four bytes remain for the length of segment {d}", .{rejection.index}),
        error.InvalidSegmentLength => report.fail(.invalid_stream, "the length of segment {d} is zero or reaches past the end of the stream", .{rejection.index}),
        error.InvalidFrame => if (rejection.frame_error) |reason|
            report.fail(.invalid_stream, "segment {d} is not a frame that the decoder accepts: {s}", .{ rejection.index, @errorName(reason) })
        else
            report.fail(.invalid_stream, "segment {d} is not a frame that the decoder accepts", .{rejection.index}),
        error.FrameLimitExceeded => report.fail(.limit_exceeded, "segment {d} declares more content than the frame limit of {d} bytes", .{ rejection.index, state.limits.max_frame_content_bytes }),
        error.DecompressedLimitExceeded => report.fail(.limit_exceeded, "the frames up to segment {d} declare more content than the limit of {d} bytes", .{ rejection.index, state.limits.max_decompressed_bytes }),
        error.InvalidPayload => report.fail(.invalid_stream, "segment {d} does not decompress to one RLP list of one or more blocks", .{rejection.index}),
    };
    result.* = .{
        .block_rlps = decompressed.rlps.ptr,
        .block_rlps_len = decompressed.rlps.len,
        .block_rlp_lens = decompressed.lens.ptr,
        .block_count = decompressed.lens.len,
    };
    return report.ok();
}

pub export fn lineth_da_decompressed_free(decompressed: ?*Decompressed) void {
    const result = decompressed orelse return;
    if (result.block_rlps) |rlps| allocator.free(rlps[0..result.block_rlps_len]);
    if (result.block_rlp_lens) |lens| allocator.free(lens[0..result.block_count]);
    result.* = std.mem.zeroes(Decompressed);
}

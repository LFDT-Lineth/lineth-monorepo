const std = @import("std");

const c = @import("lineth_da_decompressor_h");
const da_chunks = @import("da_chunks");
const decompressor_lib = @import("decompressor");
const host_streams = @import("host_streams");
const lineth_da = @import("lineth_da");
const support = @import("support");

const decompressed = @import("decompressed.zig");
const c_api = decompressor_lib.c_api;
const c_header = support.c_header;
const blob_len = decompressor_lib.decompressor.blob_len;
const Status = c_api.Status;

const gpa = std.testing.allocator;
const dictionary = lineth_da.dictionary_v2025_04_21;

// ---- the header and the exports agree ----------------------------------------------------------

test "the header and the exports declare their struct with one layout" {
    try c_header.expectSameLayout(c.lineth_da_decompressed, c_api.Decompressed);
    try std.testing.expectEqual(@sizeOf(c.lineth_da_decompressor_status), @sizeOf(Status));
}

test "the header and the library agree on the constants and the statuses" {
    try std.testing.expectEqual(@as(u32, c.LINETH_DA_DECOMPRESSOR_ABI_VERSION), c_api.lineth_da_decompressor_abi_version());
    try std.testing.expectEqual(blob_len, c.LINETH_DA_DECOMPRESSOR_BLOB_BYTES);
    try std.testing.expectEqual(decompressor_lib.decompressor.max_limit, c.LINETH_DA_DECOMPRESSOR_MAX_LIMIT);
    const statuses = .{
        .{ c.LINETH_DA_DECOMPRESSOR_OK, Status.ok },
        .{ c.LINETH_DA_DECOMPRESSOR_ERR_INVALID_ARGUMENT, Status.invalid_argument },
        .{ c.LINETH_DA_DECOMPRESSOR_ERR_INVALID_DICTIONARY, Status.invalid_dictionary },
        .{ c.LINETH_DA_DECOMPRESSOR_ERR_INVALID_STREAM, Status.invalid_stream },
        .{ c.LINETH_DA_DECOMPRESSOR_ERR_OUT_OF_MEMORY, Status.out_of_memory },
        .{ c.LINETH_DA_DECOMPRESSOR_ERR_LIMIT_EXCEEDED, Status.limit_exceeded },
    };
    inline for (statuses) |pair| try std.testing.expectEqual(pair[0], @backingInt(pair[1]));
}

test "the header declares every function the library exports, with its signature" {
    try c_header.expectDeclaresEveryExport(c, c_api, "lineth_da_decompress", 5);
}

// ---- the calls --------------------------------------------------------------------------------

var message: [256]u8 = undefined;

fn expectMessage(expected: []const u8) !void {
    try std.testing.expectEqualStrings(expected, std.mem.sliceTo(&message, 0));
}

const generous_limit: u64 = 1 << 32;

fn newDecompressorWith(max_frame_content_bytes: u64, max_decompressed_bytes: u64) !*c_api.Decompressor {
    var handle: ?*c_api.Decompressor = null;
    try std.testing.expectEqual(Status.ok, c_api.lineth_da_decompressor_new(dictionary.ptr, dictionary.len, max_frame_content_bytes, max_decompressed_bytes, &handle, &message, message.len));
    return handle.?;
}

fn newDecompressor() !*c_api.Decompressor {
    return newDecompressorWith(generous_limit, generous_limit);
}

fn decompress(handle: *c_api.Decompressor, blobs: []const [blob_len]u8, parent: u32, final: u32, out: *c_api.Decompressed) Status {
    return c_api.lineth_da_decompress(handle, @ptrCast(blobs.ptr), blobs.len, parent, final, out, &message, message.len);
}

fn expectBlocks(expected: []const []const u8, blocks: c_api.Decompressed) !void {
    try std.testing.expectEqual(expected.len, blocks.block_count);
    if (expected.len == 0) return;
    try decompressed.expectBlocks(
        expected,
        blocks.block_rlps.?[0..blocks.block_rlps_len],
        blocks.block_rlp_lens.?[0..blocks.block_count],
    );
}

test "decompress makes the blocks of the conflations of a stream through the ABI" {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var prng = std.Random.DefaultPrng.init(0xc0de);
    const conflations = try host_streams.blockConflations(a, prng.random(), &.{ 70_000, 5_000, 90_000, 20_000, 110_000 });
    var sealed = try host_streams.run(&.fresh(host_streams.genesis), conflations);
    defer host_streams.release(&sealed);
    try std.testing.expect(sealed.items.len >= 3);
    const blobs = try host_streams.blobBytes(gpa, sealed.items);
    defer gpa.free(blobs);
    const handle = try newDecompressor();
    defer c_api.lineth_da_decompressor_free(handle);

    var out: c_api.Decompressed = undefined;
    try std.testing.expectEqual(Status.ok, decompress(handle, blobs, 0, 0, &out));
    defer c_api.lineth_da_decompressed_free(&out);
    try expectBlocks(try host_streams.blockRlps(a, conflations), out);
    try expectMessage("");

    // The range of the last three conflations starts inside a blob and the handle serves another call.
    const start = host_streams.locate(sealed.items, conflations[1].end_block);
    var later: c_api.Decompressed = undefined;
    try std.testing.expectEqual(Status.ok, decompress(handle, blobs[host_streams.firstBlobAfter(start)..], start.tail, 0, &later));
    defer c_api.lineth_da_decompressed_free(&later);
    try expectBlocks(try host_streams.blockRlps(a, conflations[2..]), later);
}

test "a failed decompress returns its status, writes its message and leaves its result empty" {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var prng = std.Random.DefaultPrng.init(0x5e6);
    const made = try host_streams.blockConflations(a, prng.random(), &.{300});
    const segment = try da_chunks.segment(a, made[0].payload.?);
    const handle = try newDecompressor();
    defer c_api.lineth_da_decompressor_free(handle);

    const blob = try da_chunks.packedBlob(a, segment);
    const non_canonical: [blob_len]u8 = @splat(0xff);
    const zero_length = try da_chunks.packedBlob(a, &.{ 0, 0, 0, 0, 1 });
    const overlong = try da_chunks.packedBlob(a, &.{ 0, 0, 0, 9, 1 });
    const garbage = try da_chunks.packedBlob(a, &.{ 0, 0, 0, 3, 1, 2, 3 });
    const not_a_list = try da_chunks.packedBlob(a, try da_chunks.segment(a, "not a list"));
    const empty_conflation = try da_chunks.packedBlob(a, try da_chunks.segment(a, &.{0xc0}));
    const short_prefix = try da_chunks.packedBlob(a, segment[0..3]);
    const segment_len: u32 = @intCast(segment.len);

    const Case = struct {
        status: Status,
        message: []const u8,
        blobs: []const [blob_len]u8,
        parent: u32 = 0,
        final: u32 = 0,
    };
    const cases = [_]Case{
        .{ .status = .invalid_argument, .message = "no blobs", .blobs = &.{} },
        .{ .status = .invalid_stream, .message = "blob 0 is not the canonical packing of a payload", .blobs = &.{non_canonical} },
        .{ .status = .invalid_stream, .message = "blob 0 is followed by another blob and holds less than a full payload", .blobs = &.{ blob.*, blob.* } },
        .{ .status = .invalid_stream, .message = "the parent carry-over tail is not shorter than the payload of the first blob", .blobs = &.{blob.*}, .parent = segment_len },
        .{ .status = .invalid_stream, .message = "the final carry-over tail is not shorter than the bytes of the last blob in the range", .blobs = &.{blob.*}, .final = segment_len },
        .{ .status = .invalid_stream, .message = "fewer than four bytes remain for the length of segment 0", .blobs = &.{short_prefix.*} },
        .{ .status = .invalid_stream, .message = "the length of segment 0 is zero or reaches past the end of the stream", .blobs = &.{zero_length.*} },
        .{ .status = .invalid_stream, .message = "the length of segment 0 is zero or reaches past the end of the stream", .blobs = &.{overlong.*} },
        .{ .status = .invalid_stream, .message = "segment 0 is not a frame that the decoder accepts: MalformedFrame", .blobs = &.{garbage.*} },
        .{ .status = .invalid_stream, .message = "segment 0 does not decompress to one RLP list of one or more blocks", .blobs = &.{not_a_list.*} },
        .{ .status = .invalid_stream, .message = "segment 0 does not decompress to one RLP list of one or more blocks", .blobs = &.{empty_conflation.*} },
    };
    for (cases) |case| {
        var out: c_api.Decompressed = .{ .block_rlps = @ptrFromInt(8), .block_rlps_len = 99, .block_rlp_lens = @ptrFromInt(8), .block_count = 3 };
        try std.testing.expectEqual(case.status, decompress(handle, case.blobs, case.parent, case.final, &out));
        try std.testing.expectEqual(null, out.block_rlps);
        try std.testing.expectEqual(0, out.block_rlps_len);
        try std.testing.expectEqual(null, out.block_rlp_lens);
        try std.testing.expectEqual(0, out.block_count);
        try expectMessage(case.message);
    }

    var out: c_api.Decompressed = undefined;
    try std.testing.expectEqual(Status.ok, decompress(handle, &.{blob.*}, 0, 0, &out));
    defer c_api.lineth_da_decompressed_free(&out);
    try expectBlocks(try host_streams.blockRlps(a, made), out);
}

test "a decompressor of bytes that are not a dictionary returns invalid dictionary" {
    const not_a_dictionary: [4096]u8 = @splat('x');
    var handle: ?*c_api.Decompressor = @ptrFromInt(8);
    try std.testing.expectEqual(Status.invalid_dictionary, c_api.lineth_da_decompressor_new(&not_a_dictionary, not_a_dictionary.len, generous_limit, generous_limit, &handle, &message, message.len));
    try std.testing.expectEqual(null, handle);
    try expectMessage("not a zstd dictionary that declares an ID");
}

test "a decompress that exceeds a limit returns limit exceeded with its message, and the handle goes on" {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var prng = std.Random.DefaultPrng.init(0x5e6);
    const made = try host_streams.blockConflations(a, prng.random(), &.{300});
    const payload = made[0].payload.?;
    const segment = try da_chunks.segment(a, payload);
    const one = try da_chunks.packedBlob(a, segment);
    const two = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ segment, segment }));

    const frame_limited = try newDecompressorWith(payload.len - 1, generous_limit);
    defer c_api.lineth_da_decompressor_free(frame_limited);
    var out: c_api.Decompressed = undefined;
    try std.testing.expectEqual(Status.limit_exceeded, decompress(frame_limited, &.{one.*}, 0, 0, &out));
    try std.testing.expectEqual(null, out.block_rlps);
    try expectMessage(try std.fmt.allocPrint(a, "segment 0 declares more content than the frame limit of {d} bytes", .{payload.len - 1}));

    const total_limited = try newDecompressorWith(generous_limit, payload.len);
    defer c_api.lineth_da_decompressor_free(total_limited);
    try std.testing.expectEqual(Status.limit_exceeded, decompress(total_limited, &.{two.*}, 0, 0, &out));
    try expectMessage(try std.fmt.allocPrint(a, "the frames up to segment 1 declare more content than the limit of {d} bytes", .{payload.len}));
    try std.testing.expectEqual(Status.ok, decompress(total_limited, &.{one.*}, 0, 0, &out));
    c_api.lineth_da_decompressed_free(&out);
}

test "a decompressor with a limit outside 1 to the maximum is invalid argument" {
    var handle: ?*c_api.Decompressor = @ptrFromInt(8);
    const max = c.LINETH_DA_DECOMPRESSOR_MAX_LIMIT;
    const rejected = [_][2]u64{ .{ 0, generous_limit }, .{ generous_limit, 0 }, .{ max + 1, generous_limit }, .{ generous_limit, max + 1 } };
    for (rejected) |limits| {
        try std.testing.expectEqual(Status.invalid_argument, c_api.lineth_da_decompressor_new(dictionary.ptr, dictionary.len, limits[0], limits[1], &handle, &message, message.len));
        try std.testing.expectEqual(null, handle);
        try expectMessage("each limit has to be from 1 to 281474976710656");
        handle = @ptrFromInt(8);
    }
    try std.testing.expectEqual(Status.ok, c_api.lineth_da_decompressor_new(dictionary.ptr, dictionary.len, max, max, &handle, &message, message.len));
    c_api.lineth_da_decompressor_free(handle);
}

test "a call that lacks a required pointer returns invalid argument" {
    const handle = try newDecompressor();
    defer c_api.lineth_da_decompressor_free(handle);
    var out: c_api.Decompressed = undefined;
    var unused: ?*c_api.Decompressor = null;
    const blob: [blob_len]u8 = @splat(0);

    const statuses = [_]Status{
        c_api.lineth_da_decompressor_new(null, 5, generous_limit, generous_limit, &unused, &message, message.len),
        c_api.lineth_da_decompressor_new(dictionary.ptr, dictionary.len, generous_limit, generous_limit, null, &message, message.len),
        c_api.lineth_da_decompress(null, &blob, 1, 0, 0, &out, &message, message.len),
        c_api.lineth_da_decompress(handle, &blob, 1, 0, 0, null, &message, message.len),
        c_api.lineth_da_decompress(handle, null, 1, 0, 0, &out, &message, message.len),
    };
    for (statuses) |status| try std.testing.expectEqual(Status.invalid_argument, status);
    try std.testing.expectEqual(Status.invalid_dictionary, c_api.lineth_da_decompressor_new(null, 0, generous_limit, generous_limit, &unused, &message, message.len));
}

test "a decompressed free clears its result, and freeing nothing does nothing" {
    c_api.lineth_da_decompressor_free(null);
    c_api.lineth_da_decompressed_free(null);
    var empty: c_api.Decompressed = std.mem.zeroes(c_api.Decompressed);
    c_api.lineth_da_decompressed_free(&empty);

    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var prng = std.Random.DefaultPrng.init(1);
    const made = try host_streams.blockConflations(a, prng.random(), &.{100});
    const handle = try newDecompressor();
    defer c_api.lineth_da_decompressor_free(handle);
    const blob = try da_chunks.packedBlob(a, try da_chunks.segment(a, made[0].payload.?));

    var out: c_api.Decompressed = undefined;
    try std.testing.expectEqual(Status.ok, decompress(handle, &.{blob.*}, 0, 0, &out));
    c_api.lineth_da_decompressed_free(&out);
    try std.testing.expectEqual(null, out.block_rlps);
    try std.testing.expectEqual(0, out.block_rlps_len);
    try std.testing.expectEqual(null, out.block_rlp_lens);
    try std.testing.expectEqual(0, out.block_count);
    c_api.lineth_da_decompressed_free(&out);
}

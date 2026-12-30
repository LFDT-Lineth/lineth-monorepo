const std = @import("std");

const da_chunks = @import("da_chunks");
const decompressor_lib = @import("decompressor");
const ef_conflations = @import("ef_conflations");
const ef_fixtures = @import("ef_fixtures");
const host = @import("host");
const host_streams = @import("host_streams");
const lineth_da = @import("lineth_da");
const support = @import("support");
const zstd_frames = @import("zstd_frames");

const decompressed = @import("decompressed.zig");
const decompressor = decompressor_lib.decompressor;
const da_stream = support.da_stream;
const truncation = lineth_da.encoding.truncation;
const Kind = ef_conflations.Kind;
const Decompressor = decompressor.Decompressor;

const gpa = std.testing.allocator;
const dictionary = lineth_da.dictionary_v2025_04_21;
const blob_len = decompressor.blob_len;

const generous: decompressor.Limits = .{ .max_frame_content_bytes = 1 << 32, .max_decompressed_bytes = 1 << 32 };

fn newDecompressor() !Decompressor {
    return Decompressor.init(gpa, dictionary, generous);
}

fn expectBlocks(expected: []const []const u8, d: *Decompressor, blobs: []const [blob_len]u8, parent: u32, final: u32) !void {
    const blocks = try d.decompress(blobs, parent, final, null);
    defer blocks.deinit(gpa);
    try decompressed.expectBlocks(expected, blocks.rlps, blocks.lens);
}

// ---- round trips ------------------------------------------------------------------------------

const conflations = [_][]const Kind{
    &.{ .legacy, .fee_market, .access_list },
    &.{.set_code},
    &.{ .many_transactions, .empty_block },
    &.{.large_lists},
    &.{ .calldata_heavy, .large_block },
};

test "the blobs of a stream of real conflations decompress to their blocks" {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    const selection = try ef_conflations.shared(std.testing.io, ef_fixtures.amsterdam_blocks);
    const compressor = try host.compressor.Compressor.init(gpa, dictionary, selection.chain_id);
    defer compressor.deinit();

    const stream_conflations = try a.alloc(host_streams.Conflation, conflations.len);
    var blocks: std.ArrayList(truncation.TruncatedBlock) = .empty;
    for (conflations, stream_conflations, 1..) |kinds, *conflation, number| {
        const frame = try compressor.compress(try selection.conflationRlps(a, kinds), null);
        defer gpa.free(frame);
        conflation.* = .{ .frame = try a.dupe(u8, frame), .end_block = number };
        for (kinds) |kind| try blocks.append(a, selection.entries.get(kind).truncated);
    }
    const expected = try truncation.payloadBlocks(a, try truncation.encodeBlocks(a, a, blocks.items));

    var sealed = try host_streams.run(&.fresh(host_streams.genesis), stream_conflations);
    defer host_streams.release(&sealed);
    const blobs = try host_streams.blobBytes(gpa, sealed.items);
    defer gpa.free(blobs);

    var d = try newDecompressor();
    defer d.deinit();
    try expectBlocks(expected, &d, blobs, 0, 0);
}

const Checked = struct {
    ranges: usize = 0,
    /// The ranges that start inside a blob.
    inside_blob: usize = 0,
};

/// Decompresses every range of conflations of the scenario of `seed` that a rollup can hold: from the
/// start of the stream or a cut to a later cut, with no flush strictly inside, which would seal a
/// partial blob.
fn checkSeed(d: *Decompressor, seed: u64) !Checked {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var scenario = try host_streams.Scenario.init(a, seed);
    defer scenario.deinit();
    const blobs = try host_streams.blobBytes(a, scenario.blobs.items);
    const stream_conflations = scenario.conflations;

    var checked: Checked = .{};
    const is_cut = try a.alloc(bool, stream_conflations.len);
    @memset(is_cut, false);
    for (scenario.cuts) |cut| is_cut[cut] = true;
    for (0..stream_conflations.len) |first| {
        var first_blob: usize = 0;
        var parent: u32 = 0;
        if (first > 0) {
            if (!is_cut[first - 1]) continue;
            const start = scenario.locateCut(first - 1);
            first_blob = host_streams.firstBlobAfter(start);
            parent = start.tail;
        }
        for (first..stream_conflations.len) |last| {
            if (is_cut[last]) {
                const end = scenario.locateCut(last);
                const expected = try host_streams.blockRlps(a, stream_conflations[first .. last + 1]);
                try expectBlocks(expected, d, blobs[first_blob .. end.blob + 1], parent, end.tail);
                checked.ranges += 1;
                if (parent > 0) checked.inside_blob += 1;
            }
            if (stream_conflations[last].flush) break;
        }
    }
    return checked;
}

test "every range of conflations that a rollup can hold decompresses to its blocks" {
    var d = try newDecompressor();
    defer d.deinit();
    var total: Checked = .{};
    for (1..9) |seed| {
        const checked = try checkSeed(&d, seed);
        total.ranges += checked.ranges;
        total.inside_blob += checked.inside_blob;
    }
    try std.testing.expect(total.ranges > 8);
    try std.testing.expect(total.inside_blob > 0);
}

// ---- rejections -------------------------------------------------------------------------------

const Fixture = struct {
    arena: std.heap.ArenaAllocator,
    /// The segment of a conflation of one block.
    first: []const u8,
    /// The blocks of that conflation, as one payload.
    first_blocks: []const u8,
    first_rlps: []const []const u8,
    second: []const u8,
    second_rlps: []const []const u8,

    fn init() !Fixture {
        var arena = std.heap.ArenaAllocator.init(gpa);
        errdefer arena.deinit();
        const a = arena.allocator();
        var prng = std.Random.DefaultPrng.init(0x5e6);
        const made = try host_streams.blockConflations(a, prng.random(), &.{ 300, 500 });
        return .{
            .arena = arena,
            .first = try da_stream.lengthPrefixed(a, made[0].frame),
            .first_blocks = made[0].payload.?,
            .first_rlps = try truncation.payloadBlocks(a, made[0].payload.?),
            .second = try da_stream.lengthPrefixed(a, made[1].frame),
            .second_rlps = try truncation.payloadBlocks(a, made[1].payload.?),
        };
    }

    fn deinit(self: *Fixture) void {
        self.arena.deinit();
    }
};

/// The call is rejected with `expected`, and the decompressor goes on to decompress `good`.
fn expectRejected(
    expected: anyerror,
    d: *Decompressor,
    blobs: []const [blob_len]u8,
    parent: u32,
    final: u32,
    good: *const [blob_len]u8,
    good_blocks: []const []const u8,
) !void {
    try std.testing.expectError(expected, d.decompress(blobs, parent, final, null));
    try expectBlocks(good_blocks, d, &.{good.*}, 0, 0);
}

test "decompress rejects what the layout of the stream forbids, and the decompressor goes on" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const both = try std.mem.concat(a, u8, &.{ fixture.first, fixture.second });
    const good = try da_chunks.packedBlob(a, fixture.first);
    var d = try newDecompressor();
    defer d.deinit();

    try expectRejected(error.NoBlobs, &d, &.{}, 0, 0, good, fixture.first_rlps);

    const non_canonical: [blob_len]u8 = @splat(0xff);
    try expectRejected(error.NonCanonicalBlob, &d, &.{non_canonical}, 0, 0, good, fixture.first_rlps);
    try expectRejected(error.NonCanonicalBlob, &d, &.{ good.*, non_canonical }, 0, 0, good, fixture.first_rlps);

    try expectRejected(error.PartialBlobBeforeBlob, &d, &.{ good.*, good.* }, 0, 0, good, fixture.first_rlps);

    const two = try da_chunks.packedBlob(a, both);
    try expectRejected(error.InvalidParentCarryOverTail, &d, &.{good.*}, @intCast(fixture.first.len), 0, good, fixture.first_rlps);
    try expectRejected(error.InvalidParentCarryOverTail, &d, &.{two.*}, @intCast(both.len + 1), 0, good, fixture.first_rlps);

    try expectRejected(error.InvalidFinalCarryOverTail, &d, &.{good.*}, 0, @intCast(fixture.first.len), good, fixture.first_rlps);
    try expectRejected(error.InvalidFinalCarryOverTail, &d, &.{two.*}, @intCast(fixture.second.len), @intCast(fixture.second.len), good, fixture.first_rlps);

    // A final tail that cuts into the last segment leaves a range its segments do not tile.
    const cut_in_prefix: u32 = @intCast(fixture.second.len - 3);
    try expectRejected(error.MissingSegmentLength, &d, &.{two.*}, 0, cut_in_prefix, good, fixture.first_rlps);
    const cut_after_prefix: u32 = @intCast(fixture.second.len - 4);
    try expectRejected(error.InvalidSegmentLength, &d, &.{two.*}, 0, cut_after_prefix, good, fixture.first_rlps);
    const cut_in_frame: u32 = @intCast(fixture.second.len / 2);
    try expectRejected(error.InvalidSegmentLength, &d, &.{two.*}, 0, cut_in_frame, good, fixture.first_rlps);

    const zero_length = try da_chunks.packedBlob(a, &.{ 0, 0, 0, 0, 1, 2, 3 });
    try expectRejected(error.InvalidSegmentLength, &d, &.{zero_length.*}, 0, 0, good, fixture.first_rlps);
    const overlong = try da_chunks.packedBlob(a, &.{ 0, 0, 0, 4, 1, 2, 3 });
    try expectRejected(error.InvalidSegmentLength, &d, &.{overlong.*}, 0, 0, good, fixture.first_rlps);
}

test "decompress rejects a final tail that leaves the last blob no bytes of the range" {
    var arena_state = std.heap.ArenaAllocator.init(gpa);
    defer arena_state.deinit();
    const a = arena_state.allocator();
    var prng = std.Random.DefaultPrng.init(0x7a11);
    const stream_conflations = try host_streams.blockConflations(a, prng.random(), &.{ 90_000, 90_000, 5_000 });
    var sealed = try host_streams.run(&.fresh(host_streams.genesis), stream_conflations);
    defer host_streams.release(&sealed);
    try std.testing.expectEqual(2, sealed.items.len);
    const blobs = try host_streams.blobBytes(gpa, sealed.items);
    defer gpa.free(blobs);
    var d = try newDecompressor();
    defer d.deinit();

    const last_payload_bytes: u32 = @intCast(sealed.items[1].payload_bytes);
    try std.testing.expectError(error.InvalidFinalCarryOverTail, d.decompress(blobs, 0, last_payload_bytes, null));

    const end = host_streams.locate(sealed.items, stream_conflations[1].end_block);
    try std.testing.expectEqual(1, end.blob);
    try std.testing.expect(end.tail > 0 and end.tail < last_payload_bytes);
    const expected = try host_streams.blockRlps(a, stream_conflations[0..2]);
    try expectBlocks(expected, &d, blobs, 0, end.tail);
}

test "decompress names the blob or segment it rejects" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    var d = try newDecompressor();
    defer d.deinit();
    var rejection: decompressor.Rejection = undefined;

    const good = try da_chunks.packedBlob(a, fixture.first);
    const non_canonical: [blob_len]u8 = @splat(0xff);
    try std.testing.expectError(error.NonCanonicalBlob, d.decompress(&.{ good.*, non_canonical }, 0, 0, &rejection));
    try std.testing.expectEqual(1, rejection.index);

    var prng = std.Random.DefaultPrng.init(0x7a11);
    const spilling = try host_streams.blockConflations(a, prng.random(), &.{ 90_000, 90_000, 5_000 });
    var sealed = try host_streams.run(&.fresh(host_streams.genesis), spilling);
    defer host_streams.release(&sealed);
    const full = sealed.items[0].blob;
    const partial = sealed.items[1].blob;
    try std.testing.expectError(error.PartialBlobBeforeBlob, d.decompress(&.{ full, partial, full }, 0, 0, &rejection));
    try std.testing.expectEqual(1, rejection.index);

    const bad_frame = try da_stream.lengthPrefixed(a, "not a frame");
    const garbage_second = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, bad_frame }));
    try std.testing.expectError(error.InvalidFrame, d.decompress(&.{garbage_second.*}, 0, 0, &rejection));
    try std.testing.expectEqual(1, rejection.index);
    try std.testing.expectEqual(error.MalformedFrame, rejection.frame_error.?);

    const overlong_second = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, &.{ 0, 0, 0, 9, 1 } }));
    try std.testing.expectError(error.InvalidSegmentLength, d.decompress(&.{overlong_second.*}, 0, 0, &rejection));
    try std.testing.expectEqual(1, rejection.index);

    const not_a_list = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, try da_chunks.segment(a, "not a list") }));
    try std.testing.expectError(error.InvalidPayload, d.decompress(&.{not_a_list.*}, 0, 0, &rejection));
    try std.testing.expectEqual(1, rejection.index);

    var untouched: decompressor.Rejection = .{ .index = 77 };
    try std.testing.expectError(error.NoBlobs, d.decompress(&.{}, 0, 0, &untouched));
    try std.testing.expectEqual(77, untouched.index);
}

test "decompress rejects a segment that is not a frame carrying one list" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const good = try da_chunks.packedBlob(a, fixture.first);
    var d = try newDecompressor();
    defer d.deinit();

    const garbage = try da_chunks.packedBlob(a, try da_stream.lengthPrefixed(a, "not a frame"));
    try expectRejected(error.InvalidFrame, &d, &.{garbage.*}, 0, 0, good, fixture.first_rlps);

    const frame = fixture.first[4..];
    const truncated = try da_chunks.packedBlob(a, try da_stream.lengthPrefixed(a, frame[0 .. frame.len - 3]));
    try expectRejected(error.InvalidFrame, &d, &.{truncated.*}, 0, 0, good, fixture.first_rlps);

    const bad_magic = try a.dupe(u8, frame);
    bad_magic[0] ^= 0xff;
    const blob_of_bad_magic = try da_chunks.packedBlob(a, try da_stream.lengthPrefixed(a, bad_magic));
    try expectRejected(error.InvalidFrame, &d, &.{blob_of_bad_magic.*}, 0, 0, good, fixture.first_rlps);

    // A payload is one list of one or more lists and nothing else.
    const not_lists = [_][]const u8{ "not a list", "", &.{ 0xc0, 0xc0 }, &.{ 0xc1, 0x01, 0x02 }, &.{ 0xc2, 0x01 } };
    for (not_lists) |payload| {
        const blob = try da_chunks.packedBlob(a, try da_chunks.segment(a, payload));
        try expectRejected(error.InvalidPayload, &d, &.{blob.*}, 0, 0, good, fixture.first_rlps);
    }
    const empty_list = try da_chunks.packedBlob(a, try da_chunks.segment(a, &.{0xc0}));
    try expectRejected(error.InvalidPayload, &d, &.{empty_list.*}, 0, 0, good, fixture.first_rlps);

    const list_then_list = try da_chunks.segment(a, fixture.first_blocks);
    const mixed = try std.mem.concat(a, u8, &.{ list_then_list, try da_chunks.segment(a, "x") });
    const mixed_blob = try da_chunks.packedBlob(a, mixed);
    try expectRejected(error.InvalidPayload, &d, &.{mixed_blob.*}, 0, 0, good, fixture.first_rlps);
}

test "a range of segments decompresses to the blocks of its conflations" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const both = try std.mem.concat(a, u8, &.{ fixture.first, fixture.second });
    const blob = try da_chunks.packedBlob(a, both);
    var d = try newDecompressor();
    defer d.deinit();

    const expected = try std.mem.concat(a, []const u8, &.{ fixture.first_rlps, fixture.second_rlps });
    try expectBlocks(expected, &d, &.{blob.*}, 0, 0);
    try expectBlocks(fixture.second_rlps, &d, &.{blob.*}, @intCast(fixture.second.len), 0);
    try expectBlocks(fixture.first_rlps, &d, &.{blob.*}, 0, @intCast(fixture.second.len));
}

/// Rejects `blobs`, the segment at `index` with `expected`, and goes on to decompress `good`.
fn expectRejectedAt(
    expected: anyerror,
    index: usize,
    d: *Decompressor,
    blobs: []const [blob_len]u8,
    good: *const [blob_len]u8,
    good_blocks: []const []const u8,
) !void {
    var rejection: decompressor.Rejection = undefined;
    try std.testing.expectError(expected, d.decompress(blobs, 0, 0, &rejection));
    try std.testing.expectEqual(index, rejection.index);
    try expectBlocks(good_blocks, d, &.{good.*}, 0, 0);
}

test "a frame that declares more content than the frame limit is rejected without allocating it" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const good = try da_chunks.packedBlob(a, fixture.first);
    const frame_limit: u64 = 1000;
    var d = try Decompressor.init(gpa, dictionary, .{ .max_frame_content_bytes = frame_limit, .max_decompressed_bytes = decompressor.max_limit });
    defer d.deinit();

    const over = try da_stream.lengthPrefixed(a, try zstd_frames.declaringContentSize(a, dictionary, frame_limit + 1));
    try expectRejectedAt(error.FrameLimitExceeded, 0, &d, &.{(try da_chunks.packedBlob(a, over)).*}, good, fixture.first_rlps);
    const over_second = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, over }));
    try expectRejectedAt(error.FrameLimitExceeded, 1, &d, &.{over_second.*}, good, fixture.first_rlps);
}

test "a frame that declares more content than the decoder takes is an invalid frame at the largest limits" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const good = try da_chunks.packedBlob(a, fixture.first);
    var d = try Decompressor.init(gpa, dictionary, .{ .max_frame_content_bytes = decompressor.max_limit, .max_decompressed_bytes = decompressor.max_limit });
    defer d.deinit();

    const huge = try zstd_frames.declaringContentSize(a, dictionary, lineth_da.zstd_decoder.max_content_size + 1);
    const huge_second = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, try da_stream.lengthPrefixed(a, huge) }));
    try expectRejectedAt(error.InvalidFrame, 1, &d, &.{huge_second.*}, good, fixture.first_rlps);
}

test "frames that declare more content in all than the limit are rejected at the segment that crosses it" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const good = try da_chunks.packedBlob(a, fixture.first);
    const both = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, fixture.second }));
    const first_payload = (try zstd_frames.header(fixture.first[4..])).content_size.?;
    const second_payload = (try zstd_frames.header(fixture.second[4..])).content_size.?;
    var d = try Decompressor.init(gpa, dictionary, .{
        .max_frame_content_bytes = @max(first_payload, second_payload),
        .max_decompressed_bytes = first_payload + second_payload - 1,
    });
    defer d.deinit();

    try expectRejectedAt(error.DecompressedLimitExceeded, 1, &d, &.{both.*}, good, fixture.first_rlps);
}

test "a decompressor needs limits from 1 to the maximum" {
    const rejected = [_]decompressor.Limits{
        .{ .max_frame_content_bytes = 0, .max_decompressed_bytes = 1 },
        .{ .max_frame_content_bytes = 1, .max_decompressed_bytes = 0 },
        .{ .max_frame_content_bytes = decompressor.max_limit + 1, .max_decompressed_bytes = 1 },
        .{ .max_frame_content_bytes = 1, .max_decompressed_bytes = decompressor.max_limit + 1 },
    };
    for (rejected) |limits| try std.testing.expectError(error.InvalidLimits, Decompressor.init(gpa, dictionary, limits));
    const d = try Decompressor.init(gpa, dictionary, .{ .max_frame_content_bytes = decompressor.max_limit, .max_decompressed_bytes = 1 });
    d.deinit();
}

test "creating a decompressor rejects bytes that are not a zstd dictionary" {
    var not_a_dictionary: [4096]u8 = undefined;
    @memset(&not_a_dictionary, 'x');
    try std.testing.expectError(error.InvalidDictionary, Decompressor.init(gpa, &not_a_dictionary, generous));
    try std.testing.expectError(error.InvalidDictionary, Decompressor.init(gpa, &.{}, generous));
}

test "a decompressor keeps working after the caller frees its dictionary" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const blob = try da_chunks.packedBlob(fixture.arena.allocator(), fixture.first);

    const copy = try gpa.dupe(u8, dictionary);
    var d = try Decompressor.init(gpa, copy, generous);
    defer d.deinit();
    @memset(copy, 0);
    gpa.free(copy);

    try expectBlocks(fixture.first_rlps, &d, &.{blob.*}, 0, 0);
}

fn decompressUnderFailures(allocator: std.mem.Allocator, blobs: []const [blob_len]u8) !void {
    var d = try Decompressor.init(allocator, dictionary, generous);
    defer d.deinit();
    (try d.decompress(blobs, 0, 0, null)).deinit(allocator);
}

test "decompress reports an allocation that fails and leaks nothing" {
    var fixture = try Fixture.init();
    defer fixture.deinit();
    const a = fixture.arena.allocator();
    const blob = try da_chunks.packedBlob(a, try std.mem.concat(a, u8, &.{ fixture.first, fixture.second }));
    try std.testing.checkAllAllocationFailures(gpa, decompressUnderFailures, .{&.{blob.*}});
}

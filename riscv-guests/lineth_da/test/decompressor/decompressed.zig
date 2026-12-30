//! The comparison of decompressed blocks with the encodings they are expected to be.

const std = @import("std");

/// `rlps` holds exactly the encodings `expected` back to back, the block `i` taking `lens[i]` bytes.
pub fn expectBlocks(expected: []const []const u8, rlps: []const u8, lens: []const usize) !void {
    try std.testing.expectEqual(expected.len, lens.len);
    var offset: usize = 0;
    for (expected, lens) |block_rlp, len| {
        try std.testing.expectEqualSlices(u8, block_rlp, rlps[offset..][0..len]);
        offset += len;
    }
    try std.testing.expectEqual(rlps.len, offset);
}

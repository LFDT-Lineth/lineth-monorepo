//! The two public headers translate in one unit, so a program can include both.

const std = @import("std");

const c = @import("lineth_da_headers_h");

test "one translation unit sees the ABI versions of both headers" {
    try std.testing.expectEqual(1, c.LINETH_DA_ABI_VERSION);
    try std.testing.expectEqual(1, c.LINETH_DA_DECOMPRESSOR_ABI_VERSION);
}

//! The blob decompressor behind the C ABI of the `lineth_da_decompressor` shared library.

const c_export = @import("c_export");

pub const decompressor = @import("decompressor.zig");
pub const c_api = @import("c_api.zig");

pub const std_options = c_export.std_options;

comptime {
    _ = c_api;
}

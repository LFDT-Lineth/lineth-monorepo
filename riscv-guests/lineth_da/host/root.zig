//! The host layer over the package: the conflation compressor and the DA stream behind the C ABI of
//! the `lineth_da` shared library.

const c_export = @import("c_export");

pub const compressor = @import("compressor.zig");
pub const stream = @import("stream.zig");
pub const c_api = @import("c_api.zig");

pub const std_options = c_export.std_options;

comptime {
    _ = c_api;
}

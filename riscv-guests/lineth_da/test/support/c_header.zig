//! The agreement of a C header, translated by the build, with the Zig declarations of the exports
//! behind it.

const std = @import("std");

/// `C` and `Z` are structs of one size and alignment whose fields agree in name, offset and size.
pub fn expectSameLayout(comptime C: type, comptime Z: type) !void {
    try std.testing.expectEqual(@sizeOf(C), @sizeOf(Z));
    try std.testing.expectEqual(@alignOf(C), @alignOf(Z));
    const c_info = @typeInfo(C).@"struct";
    const z_info = @typeInfo(Z).@"struct";
    try std.testing.expectEqual(c_info.field_names.len, z_info.field_names.len);
    inline for (c_info.field_names, c_info.field_types, z_info.field_names, z_info.field_types) |c_name, c_type, z_name, z_type| {
        try std.testing.expectEqualStrings(c_name, z_name);
        try std.testing.expectEqual(@offsetOf(C, c_name), @offsetOf(Z, z_name));
        try std.testing.expectEqual(@sizeOf(c_type), @sizeOf(z_type));
    }
}

/// The function `name` of the header `c` and of the exports `c_api` take parameters and return a
/// result of the same sizes.
pub fn expectSameSignature(comptime c: type, comptime c_api: type, comptime name: []const u8) !void {
    const c_fn = @typeInfo(@TypeOf(@field(c, name))).@"fn";
    const z_fn = @typeInfo(@TypeOf(@field(c_api, name))).@"fn";
    try std.testing.expectEqual(c_fn.param_types.len, z_fn.param_types.len);
    inline for (c_fn.param_types, z_fn.param_types) |c_param, z_param| {
        try std.testing.expectEqual(@sizeOf(c_param.?), @sizeOf(z_param.?));
    }
    try std.testing.expectEqual(@sizeOf(c_fn.return_type orelse void), @sizeOf(z_fn.return_type orelse void));
}

fn isFunction(comptime T: type, comptime prefix: []const u8, comptime name: []const u8) bool {
    return std.mem.startsWith(u8, name, prefix) and @typeInfo(@TypeOf(@field(T, name))) == .@"fn";
}

/// The header `c` declares `count` functions whose names start with `prefix`, with the signatures
/// of the exports of `c_api`, and those are all the functions of that prefix `c_api` exports.
pub fn expectDeclaresEveryExport(comptime c: type, comptime c_api: type, comptime prefix: []const u8, count: usize) !void {
    @setEvalBranchQuota(1_000_000);
    var declared: usize = 0;
    inline for (@typeInfo(c).@"struct".decl_names) |name| {
        if (comptime isFunction(c, prefix, name)) {
            try expectSameSignature(c, c_api, name);
            declared += 1;
        }
    }
    var exported: usize = 0;
    inline for (@typeInfo(c_api).@"struct".decl_names) |name| {
        if (comptime isFunction(c_api, prefix, name)) {
            try std.testing.expect(@hasDecl(c, name));
            exported += 1;
        }
    }
    try std.testing.expectEqual(count, declared);
    try std.testing.expectEqual(declared, exported);
}

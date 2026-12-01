const abi = @import("zkvm_abi");

/// Fails the compilation unless `impl` has the type the headers declare for `name`.
pub fn conforms(comptime name: []const u8, comptime impl: anytype) void {
    const Declared = @TypeOf(@field(abi, name));
    if (@TypeOf(impl) != Declared) @compileError("the definition of " ++ name ++ " is " ++ @typeName(@TypeOf(impl)) ++ ", its declaration is " ++ @typeName(Declared));
}

//! The zkVM C interface of the guests, as a Zig package.
//!
//! The interface is four headers. `zkvm_accelerators.h` and `zkvm_io.h` come from the
//! `zkvm_standards` dependency, pinned to a commit of zkvm-standards. `include/` holds `zkvm_std.h`,
//! the runtime interface proposed to the standard, `lineth_accelerators.h` with the `lineth_zkvm_*`
//! extensions, and `zkvm_abi.h`, which includes all four.
//!
//! Module `zkvm_abi` is `zkvm_abi.h` translated for the target, so every declaration shares one set
//! of types. A hosted target also sees the host section of `lineth_accelerators.h`. Module `zkvm_calls` holds slice-based calls over the interface.
//!
//! The package takes the target alone, so every package of a program that asks for it with that
//! target shares one instance:
//!   const abi = common.zkvmAbi(b, target);
//!   module.addImport("zkvm_calls", abi.module("zkvm_calls"));

const std = @import("std");
const common = @import("build_common");

pub fn build(b: *std.Build) void {
    common.requireZigVersion();
    const target = common.standardGuestTarget(b);

    const translated = b.addTranslateC(.{
        .root_source_file = b.path("include/zkvm_abi.h"),
        .target = target,
        .optimize = .Debug,
        // The interface uses the compiler's own headers only.
        .link_libc = false,
    });
    const standards = b.dependency("zkvm_standards", .{});
    translated.addIncludePath(standards.path("standards/c-interface-accelerators"));
    translated.addIncludePath(standards.path("standards/io-interface"));
    if (target.result.os.tag != .freestanding) translated.defineCMacro("LINETH_ZKVM_HOST", null);
    const abi = translated.addModule("zkvm_abi");

    _ = b.addModule("zkvm_calls", .{
        .root_source_file = b.path("src/zkvm_calls.zig"),
        .imports = &.{.{ .name = "zkvm_abi", .module = abi }},
    });
}

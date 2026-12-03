//! Builds Constantine static archives for the guest and host FFI tests, and names the include
//! directory of its C headers.
//! Tool locations are overridable with `NIM`, `NIMBLE`, and `LLVM_AR`.

const std = @import("std");
const common = @import("build_common");

const Toolchain = struct {
    nim: []const u8,
    nimble: []const u8,
    llvm_ar: []const u8,
    llvm_nm: []const u8,
};

fn envOr(b: *std.Build, key: []const u8, default: []const u8) []const u8 {
    return b.graph.environ_map.get(key) orelse default;
}

/// Locates `nim`, `nimble`, and `llvm-ar`.
fn resolveToolchain(b: *std.Build) Toolchain {
    // Homebrew's LLVM is keg-only on macOS, so add its stable prefix explicitly.
    const extra: []const []const u8 = if (b.graph.host.result.os.tag == .macos)
        &.{"/opt/homebrew/opt/llvm/bin"}
    else
        &.{};
    return .{
        .nim = findTool(b, &.{envOr(b, "NIM", "nim")}, extra),
        .nimble = findTool(b, &.{envOr(b, "NIMBLE", "nimble")}, extra),
        .llvm_ar = findToolCandidates(b, "LLVM_AR", &.{ "llvm-ar", "llvm-ar-21", "llvm-ar-20", "llvm-ar-19", "llvm-ar-18" }, extra),
        .llvm_nm = findToolCandidates(b, "LLVM_NM", &.{ "llvm-nm", "llvm-nm-21", "llvm-nm-20", "llvm-nm-19", "llvm-nm-18" }, extra),
    };
}

/// Searches the search prefixes and PATH for the first of `names`, then `fallback_dirs`.
fn findTool(b: *std.Build, names: []const []const u8, fallback_dirs: []const []const u8) []const u8 {
    if (b.findProgram(.{ .names = names })) |found| return found;
    for (fallback_dirs) |dir| {
        for (names) |name| {
            if (b.findProgram(.{ .names = &.{b.pathJoin(&.{ dir, name })} })) |found| return found;
        }
    }
    std.debug.print(
        "error: required tool '{s}' not found; install it with: make -C riscv-guests install-constantine-deps\n",
        .{names[0]},
    );
    std.process.exit(1);
}

fn findToolCandidates(
    b: *std.Build,
    env_key: []const u8,
    candidates: []const []const u8,
    extra: []const []const u8,
) []const u8 {
    if (b.graph.environ_map.get(env_key)) |name| return findTool(b, &.{name}, extra);
    return findTool(b, candidates, extra);
}

pub fn build(b: *std.Build) void {
    const tc = resolveToolchain(b);
    // Forwarded to the fork's nimble task as CTT_EXTERN_FIELD_ACCEL. The host archive never uses it.
    const ctt_field_accel = b.option(bool, "ctt-field-accel", "delegate constantine field operations to the extern lineth_zkvm_field_op_{256,384} (default: false)") orelse false;
    // Fetched on demand, by builds that use one of the archives.
    const ctt = b.lazyDependency("constantine", .{}) orelse return;
    // Build the rv64 archive in place and the host archive into Zig output dirs.
    const tree = ctt.path(".");

    b.addNamedLazyPath("include", ctt.path("include"));
    b.addNamedLazyPath("riscv_staticlib", buildRiscv(b, tc, tree, ctt_field_accel));
    b.addNamedLazyPath("host_staticlib", buildHost(b, tc, tree));
}

const NIM_BINDINGS = "bindings/lib_constantine.nim";

/// Nim's counterpart of the guest optimize mode.
const nim_opt_flag = switch (common.default_guest_optimize) {
    .small => "--opt:size",
    .fast, .safe => "--opt:speed",
    .debug => "--opt:none",
};

fn buildRiscv(b: *std.Build, tc: Toolchain, tree: std.Build.LazyPath, ctt_field_accel: bool) std.Build.LazyPath {
    // Run the fork's rv64im-freestanding build in Zig's writable temporary output directory.
    const out = b.tmpPath();
    const task = b.addSystemCommand(&.{
        "sh",
        "-c",
        \\export CTT_OUTDIR="$1" CTT_NIMCACHE="$1/nimcache" NIM="$3 $6" LLVM_AR="$4" LLVM_NM="$5" CTT_EXTERN_FIELD_ACCEL="$7"
        \\exec "$2" -y make_lib_riscv64_freestanding
        ,
        "nimble make_lib_riscv64_freestanding (rv64im)",
    });
    task.setName("nimble make_lib_riscv64_freestanding (rv64im)");
    task.setCwd(tree);
    task.addDirectoryArg2(out, .{});
    task.addArgs(&.{ tc.nimble, tc.nim, tc.llvm_ar, tc.llvm_nm, nim_opt_flag, if (ctt_field_accel) "1" else "0" });
    const archive = out.join(b.allocator, "libconstantine.riscv64.a") catch @panic("oom");

    const allocator_obj = b.addObject(.{
        .name = "ctt_allocator_rv64",
        .root_module = b.createModule(.{
            .root_source_file = b.path("c_allocator.zig"),
            .target = b.resolveTargetQuery(common.guest_target_query),
            .optimize = common.default_guest_optimize,
        }),
    });

    const merged = mergeArchive(b, tc, "constantine rv64", archive, allocator_obj.getEmittedBin(), "libguest_crypto_ctt.a");
    // Merge after the task that produces the archive.
    merged.step.step.dependOn(&task.step);
    return merged.archive;
}

/// Shared `nim c` flags.
fn nimCmd(b: *std.Build, tc: Toolchain, tree: std.Build.LazyPath, name: []const u8) *std.Build.Step.Run {
    const nim = b.addSystemCommand(&.{
        tc.nim,             "c",                         "--cc:clang",
        "--mm:arc",         "-d:useMalloc",              "--panics:on",
        "-d:CTT_ASM=false", "--threads:on",              "--noMain",
        "--app:staticlib",  "--nimMainPrefix:ctt_init_", "-d:release",
        "-d:danger",        nim_opt_flag,
    });
    nim.setName(name);
    nim.setCwd(tree); // `config.nims` resolves relative paths from cwd
    return nim;
}

fn buildHost(b: *std.Build, tc: Toolchain, tree: std.Build.LazyPath) std.Build.LazyPath {
    const nim = nimCmd(b, tc, tree, "nim compile constantine (host)");
    // The host archive embeds the full trusted setup and exposes the whole KZG API: verification,
    // commitments and proofs.
    nim.addArgs(&.{ "-d:CTT_EMBEDDED_KZG", "-d:noSignalHandler" });
    // Position-independent objects, so a Linux shared library can link the archive.
    if (b.graph.host.result.os.tag == .linux) nim.addArg("--passC:-fPIC");
    _ = nim.addOutputDirectoryArg2("host", .{ .prefix = "--outdir:" });
    const nimcache = nim.addOutputDirectoryArg2("host-nimcache", .{ .prefix = "--nimcache:" });
    _ = nimcache; // declared as a cache output
    const archive = nim.addOutputFileArg2("libconstantine.host.a", .{ .prefix = "--out:" });
    nim.addFileArg2(tree.join(b.allocator, NIM_BINDINGS) catch @panic("oom"), .{});

    return archive;
}

/// Merges the allocator object into the Nim-built archive with an `llvm-ar` MRI script.
const Merged = struct { step: *std.Build.Step.Run, archive: std.Build.LazyPath };

fn mergeArchive(b: *std.Build, tc: Toolchain, name: []const u8, lib: std.Build.LazyPath, allocator_obj: std.Build.LazyPath, out_name: []const u8) Merged {
    const merge = b.addSystemCommand(&.{
        "sh",                        "-c",
        \\"$1" -M <<EOF
        \\create $3
        \\addlib $2
        \\addmod $4
        \\save
        \\end
        \\EOF
        ,
        b.fmt("merge {s}", .{name}),
    });
    merge.setName(b.fmt("archive + merge {s}", .{name}));
    merge.addArgs(&.{tc.llvm_ar}); // $1
    merge.addFileArg2(lib, .{}); // $2
    const out = merge.addOutputFileArg2(out_name, .{}); // $3
    merge.addFileArg2(allocator_obj, .{}); // $4
    return .{ .step = merge, .archive = out };
}

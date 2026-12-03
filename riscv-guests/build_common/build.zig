//! Shared build helpers for the riscv-guests packages — deliberately only the **guest-agnostic**
//! bits: the pinned toolchain, the common freestanding rv64im target (every guest targets the same
//! ZkC profile), freestanding-linkage hygiene, the package layout (`src/root.zig` is the package
//! module, `src/main.zig` the guest entry point), the standalone-ELF link (entry stub + memory
//! layout, shared because every guest links the same way), the crypto-provider options and the
//! accelerator package they select, the host build of the `zkvm_*` crypto providers that native
//! tests and tools link, the host module that runs a guest ELF under zkc, and small utilities.
//!
//! Anything tied to a specific workload stays in the guest that uses it. In particular the zesu /
//! EVM-execution wiring (executor + SSZ module imports) lives in l2-execution's build.zig: the
//! rollup and rollup-aggregation guests run no EVM (they do KZG/compression and recursive proof
//! verification), so that wiring is not common.
//!
//! Each guest pulls this in via a `build_common` path dependency in its build.zig.zon plus
//! `const common = @import("build_common");`. Never built on its own — `build()` is a no-op.

const std = @import("std");
const builtin = @import("builtin");

/// The one Zig toolchain pinned for all guests (kept in sync with riscv-guests/.zigversion).
pub const required_zig_version = "0.17.1";

/// Abort unless the active Zig matches the pinned toolchain.
pub fn requireZigVersion() void {
    if (!std.mem.eql(u8, builtin.zig_version_string, required_zig_version)) {
        std.debug.print(
            "riscv-guests requires Zig {s}; found {s}\n",
            .{ required_zig_version, builtin.zig_version_string },
        );
        @panic("unsupported Zig version");
    }
}

/// The freestanding rv64im target every guest builds for (the Lineth ZkC interpreter profile:
/// base RV64I + M, soft-float, no A/C/D/F/Zicsr).
pub const guest_target_query: std.Target.Query = .{
    .cpu_arch = .riscv64,
    .cpu_model = .{ .explicit = &std.Target.riscv.cpu.generic_rv64 },
    .cpu_features_add = std.Target.riscv.featureSet(&.{.m}),
    .cpu_features_sub = std.Target.riscv.featureSet(&.{ .a, .c, .d, .f, .zicsr, .zaamo, .zalrsc }),
    .os_tag = .freestanding,
    .abi = .none,
};

/// The guest target, overridable on the CLI like any standard target.
pub fn standardGuestTarget(b: *std.Build) std.Build.ResolvedTarget {
    return b.standardTargetOptions(.{ .default_target = guest_target_query });
}

/// The optimize mode a guest builds in when `-Doptimize` is absent.
pub const default_guest_optimize: std.lang.Optimize = .small;

/// The `-Doptimize` option of a guest package: a plain option, which a consumer sets through
/// `b.dependency(..., .{ .optimize = ... })`.
pub fn standardGuestOptimize(b: *std.Build) std.lang.Optimize {
    const description = b.fmt("Optimization mode (default: {t})", .{default_guest_optimize});
    return b.option(std.lang.Optimize, "optimize", description) orelse default_guest_optimize;
}

/// The package module: `src/root.zig` for one target, plus the package's declared dependency
/// imports. Files under `src/` import each other by relative path, so this one module reaches every
/// source file; callers create it once per target they build for.
pub fn createPackageModule(
    b: *std.Build,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    imports: []const std.Build.Module.Import,
) *std.Build.Module {
    return b.createModule(packageModuleOptions(b, target, optimize, imports));
}

/// What the package module is created from, for a package that publishes it with `addModule`.
pub fn packageModuleOptions(
    b: *std.Build,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    imports: []const std.Build.Module.Import,
) std.Build.Module.CreateOptions {
    return .{
        .root_source_file = b.path("src/root.zig"),
        .target = target,
        .optimize = optimize,
        .imports = imports,
    };
}

pub const GuestOptions = struct {
    /// Name of the installed ELF.
    name: []const u8,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    /// Modules `src/main.zig` names: the package module and any dependency it uses directly.
    imports: []const std.Build.Module.Import,
    code_model: std.lang.CodeModel = .default,
};

/// Builds the guest ELF from the entry point `src/main.zig` and installs it via `installGuestElf`.
/// Call after the package module and its dependency imports are fully wired: the freestanding
/// linkage pass walks the module graph as it stands.
pub fn addGuest(b: *std.Build, options: GuestOptions) void {
    const entry = b.createModule(.{
        .root_source_file = b.path("src/main.zig"),
        .target = options.target,
        .optimize = options.optimize,
        .imports = options.imports,
        .code_model = options.code_model,
    });
    clearFreestandingNativeLinkage(b, entry);
    installGuestElf(b, entry, options.name);
}

/// Package-relative paths of the files directly in `sub_dir` of `b`'s package whose names end in
/// `suffix`, sorted. A missing `sub_dir` yields an empty list.
pub fn filesIn(b: *std.Build, sub_dir: []const u8, suffix: []const u8) []const []const u8 {
    const io = b.graph.io;
    b.dependOnDirectoryContents(b.path(sub_dir));
    var dir = b.root.openDir(io, sub_dir, .{ .iterate = true }) catch |err| switch (err) {
        error.FileNotFound => return &.{},
        else => std.debug.panic("cannot open {s}: {s}", .{ sub_dir, @errorName(err) }),
    };
    defer dir.close(io);

    var paths: std.ArrayList([]const u8) = .empty;
    var it = dir.iterate();
    while (it.next(io) catch |err| std.debug.panic("cannot scan {s}: {s}", .{ sub_dir, @errorName(err) })) |entry| {
        if (entry.kind != .file or !std.mem.endsWith(u8, entry.name, suffix)) continue;
        paths.append(b.allocator, b.pathJoin(&.{ sub_dir, entry.name })) catch @panic("OOM");
    }
    std.mem.sort([]const u8, paths.items, {}, struct {
        fn lessThan(_: void, lhs: []const u8, rhs: []const u8) bool {
            return std.mem.lessThan(u8, lhs, rhs);
        }
    }.lessThan);
    return paths.items;
}

/// How native (host) roots are built: the target and optimize mode they compile for, plus the
/// modules every root imports.
pub const NativeOptions = struct {
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize = .debug,
    imports: []const std.Build.Module.Import = &.{},
};

pub const TestsOptions = struct {
    dir: []const u8 = "test",
    suffix: []const u8 = "_test.zig",
};

pub const ToolsOptions = struct {
    dir: []const u8 = "tools",
};

/// Every `<dir>/*<suffix>` file as a native test root, run by `step`; returned keyed by root path.
/// Callers add any link inputs to the returned artifacts.
pub fn addTests(
    b: *std.Build,
    step: *std.Build.Step,
    native: NativeOptions,
    layout: TestsOptions,
) std.StringHashMap(*std.Build.Step.Compile) {
    var tests = std.StringHashMap(*std.Build.Step.Compile).init(b.allocator);
    for (filesIn(b, layout.dir, layout.suffix)) |root| {
        const compile = b.addTest(.{ .root_module = nativeRoot(b, root, native) });
        step.dependOn(&b.addRunArtifact(compile).step);
        tests.put(root, compile) catch @panic("OOM");
    }
    return tests;
}

/// Every `<dir>/*.zig` file as a native executable named after its file stem; returned keyed by
/// name. Nothing is installed or run: callers wire the install and run steps they want.
pub fn addTools(
    b: *std.Build,
    native: NativeOptions,
    layout: ToolsOptions,
) std.StringHashMap(*std.Build.Step.Compile) {
    var tools = std.StringHashMap(*std.Build.Step.Compile).init(b.allocator);
    for (filesIn(b, layout.dir, ".zig")) |root| {
        const name = std.fs.path.stem(root);
        const exe = b.addExecutable(.{ .name = name, .root_module = nativeRoot(b, root, native) });
        tools.put(name, exe) catch @panic("OOM");
    }
    return tools;
}

fn nativeRoot(b: *std.Build, root_file: []const u8, native: NativeOptions) *std.Build.Module {
    return b.createModule(.{
        .root_source_file = b.path(root_file),
        .target = native.target,
        .optimize = native.optimize,
        .imports = native.imports,
    });
}

/// The host module that runs a guest ELF under zkc (`zkc.zig`).
pub fn zkcModule(b: *std.Build, target: std.Build.ResolvedTarget, optimize: std.lang.Optimize) *std.Build.Module {
    return b.createModule(.{
        .root_source_file = b.dependency("build_common", .{}).path("zkc.zig"),
        .target = target,
        .optimize = optimize,
    });
}

/// Adds the `zkc-smoke` step, which runs a guest ELF under zkc and compares its output with the
/// native statement's; the options of `zkc_smoke.zig` follow `--`.
pub fn addZkcSmokeStep(b: *std.Build, target: std.Build.ResolvedTarget, optimize: std.lang.Optimize) void {
    const smoke = b.addExecutable(.{
        .name = "zkc_smoke",
        .root_module = b.createModule(.{
            .root_source_file = b.dependency("build_common", .{}).path("zkc_smoke.zig"),
            .target = target,
            .optimize = optimize,
            .imports = &.{.{ .name = "zkc", .module = zkcModule(b, target, optimize) }},
        }),
    });
    const run = b.addRunArtifact(smoke);
    run.addPassthruArgs();
    b.step("zkc-smoke", "Run a guest ELF under zkc and compare its output with the native statement's").dependOn(&run.step);
}

pub fn parseAddress(comptime name: []const u8, value: []const u8) u64 {
    return std.fmt.parseInt(u64, value, 0) catch @panic("invalid -D" ++ name ++ " value");
}

/// The secp256k1 ecrecover/verify provider of `zkvm_provide`: standard zig or the Constantine staticlib.
pub const Secp256k1Backend = enum { std, constantine };

/// The `-D` options that select the crypto providers behind the guests' `zkvm_*` symbols.
pub const CryptoOptions = struct {
    /// Keccak provider: the arithmetization wrapper (prover-accelerated custom op) or standard zig keccak.
    keccak_accel: bool = false,
    secp256k1_backend: Secp256k1Backend = .constantine,
    /// Constantine delegates its field operations to the field accelerator (guest only). Off by
    /// default: the arithmetization on main has no FIELD_OP_SYSCALL.
    ctt_field_accel: bool = false,

    pub fn parse(b: *std.Build) CryptoOptions {
        return parseIfSet(b) orelse .{};
    }

    /// The options with an unset one at its default; null when none is set.
    pub fn parseIfSet(b: *std.Build) ?CryptoOptions {
        const default: CryptoOptions = .{};
        const keccak_accel = b.option(bool, "keccak-accel", "Use the arithmetization keccak wrapper instead of standard zig keccak (default: unaccelerated)");
        const secp256k1_backend = b.option(Secp256k1Backend, "secp256k1-backend", "secp256k1 ecrecover/verify provider: constantine (default) or std");
        const ctt_field_accel = b.option(bool, "ctt-field-accel", "Delegate Constantine field operations to the field accelerator ECALL, guest only (default: false)");
        if (keccak_accel == null and secp256k1_backend == null and ctt_field_accel == null) return null;
        return .{
            .keccak_accel = keccak_accel orelse default.keccak_accel,
            .secp256k1_backend = secp256k1_backend orelse default.secp256k1_backend,
            .ctt_field_accel = ctt_field_accel orelse default.ctt_field_accel,
        };
    }

    /// The options of a native build: the arithmetization keccak wrapper and the field accelerator exist on the guest target only.
    pub fn native(crypto: CryptoOptions) CryptoOptions {
        return .{ .keccak_accel = false, .secp256k1_backend = crypto.secp256k1_backend, .ctt_field_accel = false };
    }
};

/// The zkVM C interface package for `target`. It takes the target alone, so every package of a
/// program shares one instance of its modules.
pub fn zkvmAbi(b: *std.Build, target: std.Build.ResolvedTarget) *std.Build.Dependency {
    return b.dependency("lineth_zkvm_abi", .{ .target = target });
}

/// The accelerator package with its opt-in `zkvm_*` providers. The wrappers and every provider
/// module come from this one instance, so they share one set of sources and build options.
pub fn acceleratorsDependency(
    b: *std.Build,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    crypto: CryptoOptions,
) *std.Build.Dependency {
    return b.dependency("lineth_accelerators", .{
        .target = target,
        .optimize = optimize,
        .@"zkvm-provide" = true,
        .@"keccak-accel" = crypto.keccak_accel,
        .@"secp256k1-backend" = crypto.secp256k1_backend,
        .@"ctt-field-accel" = crypto.ctt_field_accel,
    });
}

/// The host build of the `zkvm_*` crypto providers, which native tests and tools link: the
/// Constantine-backed provider module as an object, and the Constantine archive it needs, with
/// Constantine's C declarations translated for the target for the modules that call the archive.
pub const HostCrypto = struct {
    provider: *std.Build.Step.Compile,
    constantine: std.Build.LazyPath,
    constantine_c: *std.Build.Module,

    /// The host crypto of `target`, built from the accelerator package with the native form of
    /// `crypto`. The provider is compiled optimized, whatever the mode of the artifacts that link
    /// it. Null while the Constantine archive is not fetched, as `init`.
    pub fn forTarget(b: *std.Build, target: std.Build.ResolvedTarget, crypto: CryptoOptions) ?HostCrypto {
        return init(b, acceleratorsDependency(b, target, .safe, crypto.native()));
    }

    /// `accelerators` is the `lineth_accelerators` dependency built with `-Dzkvm-provide` for the
    /// native target, which publishes the Constantine archive of its provider as
    /// `zkvm_provide_archive` and its declarations as `constantine_c`. Null until the archive exists:
    /// it is fetched on demand and the build reruns once it is.
    pub fn init(b: *std.Build, accelerators: *std.Build.Dependency) ?HostCrypto {
        const constantine = accelerators.builder.named_lazy_paths.get("zkvm_provide_archive") orelse return null;
        return .{
            .provider = b.addObject(.{ .name = "zkvm_provide", .root_module = accelerators.module("zkvm_provide") }),
            .constantine = constantine,
            .constantine_c = accelerators.module("constantine_c"),
        };
    }

    pub fn link(crypto: HostCrypto, artifact: *std.Build.Step.Compile) void {
        artifact.root_module.addObject(crypto.provider);
        artifact.root_module.addObjectFile(crypto.constantine);
        artifact.root_module.link_libc = true;
    }

    pub fn linkAll(crypto: HostCrypto, artifacts: std.StringHashMap(*std.Build.Step.Compile)) void {
        var it = artifacts.valueIterator();
        while (it.next()) |artifact| crypto.link(artifact.*);
    }
};

/// Clear native libc/libcpp linkage across a module graph — freestanding rv64im guests must not
/// link a host libc, but imported modules may default to it.
pub fn clearFreestandingNativeLinkage(b: *std.Build, module: *std.Build.Module) void {
    var seen = std.AutoHashMap(*std.Build.Module, void).init(b.allocator);
    clearFreestandingNativeLinkageInner(&seen, module);
}

fn clearFreestandingNativeLinkageInner(
    seen: *std.AutoHashMap(*std.Build.Module, void),
    module: *std.Build.Module,
) void {
    if (seen.get(module) != null) return;
    seen.put(module, {}) catch @panic("OOM");

    if (@hasField(std.Build.Module, "link_libc")) {
        module.link_libc = false;
    }
    if (@hasField(std.Build.Module, "link_libcpp")) {
        module.link_libcpp = false;
    }

    var imports = module.import_table.iterator();
    while (imports.next()) |entry| {
        clearFreestandingNativeLinkageInner(seen, entry.value_ptr.*);
    }
}

// Standalone-ELF link inputs, shared by every guest: the entry stub (sets sp, calls main) and the
// rv64im memory layout. @embedFile-d into the build runner from build_common's own directory, so the
// helper below needs no path-dependency gymnastics to reach them (b.path would resolve against the
// *guest*, not here).
const entry_stub_source = @embedFile("start.s");
const linker_script_source = @embedFile("linker_script.ld");
// Word-wise memcpy/memmove/memset replacing compiler_rt's `small`-mode byte loops (see mem.s).
const mem_source = @embedFile("mem.s");

/// Links a guest into its default deliverable: a **statically-linked rv64im ELF**, which is the
/// zkvm-standards riscv-target artifact ("Object Format: ELF, statically linked"):
/// https://github.com/eth-act/zkvm-standards/blob/main/standards/riscv-target/target.md
///
/// There is deliberately no relocatable-`.o` path: a `.o` is not statically linked, and the ZkC
/// interpreter loads a finished ELF (via ELF→JSON, which reads PT_LOAD segments + an entry point) —
/// it does not perform a final link. Every guest links the same way, so the entry stub and memory
/// layout live here and are shared.
///
/// `root_module` must be the guest's fully-wired root module (all imports added, freestanding linkage
/// cleared, `code_model` set). On top of that this helper adds the pieces a final link needs:
///   • the entry stub (start.s: set sp from the linker script, then call main),
///   • the rv64im memory layout (linker_script.ld: stack @0, program @0x00800000, input @0x08800000,
///     heap @0x48800000 — kept in sync with arithmetization/src/test per PR #3332),
///   • word-wise `memcpy` / `memmove` / `memset` (mem.s), overriding compiler_rt's weak `small`-mode
///     byte loops (riscv64 guests only),
///   • dead-section GC, so the linked ELF drops unreferenced code.
/// Zig links its own soft-float compiler_rt (`__udivti3`, the other `mem*`) automatically.
///
/// Installed by the DEFAULT build (`zig build` → zig-out/bin/<name>); also reachable via the `elf`
/// step alias. NOTE: linker_script.ld's IN origin assumes the default `-Din-origin`
/// (0x08800000); a guest built with a custom offset needs a matching linker script.
pub fn installGuestElf(b: *std.Build, root_module: *std.Build.Module, guest_name: []const u8) void {
    const wf = b.addWriteFiles();
    // A stripped ELF holds the same bytes on every build machine.
    if (root_module.strip == null) root_module.strip = true;
    const exe = b.addExecutable(.{ .name = guest_name, .root_module = root_module });
    exe.root_module.addAssemblyFile(wf.add("start.s", entry_stub_source));
    if (root_module.resolved_target.?.result.cpu.arch == .riscv64) {
        exe.root_module.addAssemblyFile(wf.add("mem.s", mem_source));
    }
    exe.setLinkerScript(wf.add("linker_script.ld", linker_script_source));
    exe.link_gc_sections = true;

    const install = b.addInstallArtifact(exe, .{});
    b.getInstallStep().dependOn(&install.step); // default `zig build` yields the statically-linked ELF
    b.step("elf", "Alias for the default build — the statically-linked ZkC ELF").dependOn(&install.step);

    const release_dir = b.option([]const u8, "release-dir", "Directory for the release ELF") orelse "zig-out/release";
    const program_id_file = b.option([]const u8, "program-id-file", "Path to write the ELF Program ID") orelse "zig-out/program-id";
    const release_guest = b.option([]const u8, "release-guest", "Guest name for the release ELF") orelse "";
    const release_version = b.option([]const u8, "release-version", "Bare release version for the release ELF") orelse "";
    const program_id_tool = b.addExecutable(.{
        .name = "program-id",
        .root_module = b.createModule(.{
            .root_source_file = b.dependency("build_common", .{}).path("program_id.zig"),
            .target = b.resolveTargetQuery(.{}),
            .optimize = .debug,
        }),
    });
    const program_id = b.addRunArtifact(program_id_tool);
    program_id.addFileArg2(exe.getEmittedBin(), .{});
    program_id.addArg(release_dir);
    program_id.addArg(program_id_file);
    program_id.addArg(release_guest);
    program_id.addArg(release_version);
    program_id.stdio = .inherit;
    program_id.has_side_effects = true;
    b.step("program-id", "Stage the versioned guest ELF with its Keccak-256 Program ID").dependOn(&program_id.step);
}

/// build_common is consumed via `@import`; it has no steps of its own.
pub fn build(b: *std.Build) void {
    _ = b;
}

const std = @import("std");
const common = @import("build_common");

const Import = std.Build.Module.Import;
const Compile = std.Build.Step.Compile;
const Tools = std.StringHashMap(*Compile);

pub fn build(b: *std.Build) void {
    common.requireZigVersion();

    const options = Options.parse(b);
    addGuestProgram(b, options);
    if (!options.host_tools) return;

    const unit = Host.init(b, options.host_target, .debug, null, options.verifier_system, .public);
    const crypto = common.HostCrypto.forTarget(b, options.host_target, options.crypto) orelse return;
    const tools = addHostTools(b, unit, crypto);
    addHostTests(b, options, unit, crypto);
    addFixtureStep(b, tools);
    addFetchBlocksStep(b, tools);
    common.addZkcSmokeStep(b, unit.native.target, unit.native.optimize);
}

/// Every `-D` option of this package, read once.
const Options = struct {
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    crypto: common.CryptoOptions,
    host_tools: bool,
    /// Directory holding the EF zkevm fixtures; its `blockchain_tests/` is the corpus.
    zkevm_fixtures: ?std.Build.LazyPath,
    /// Generated Zig verifier system file forwarded to `lineth_recursion`.
    verifier_system: ?std.Build.LazyPath,
    host_target: std.Build.ResolvedTarget,

    fn parse(b: *std.Build) Options {
        // All guests target the same freestanding rv64im profile.
        const target = common.standardGuestTarget(b);
        const optimize = common.standardGuestOptimize(b);
        const host_tools = b.option(bool, "host-tools", "Build native test and helper targets") orelse false;
        const zkevm_fixtures = b.option(std.Build.LazyPath, "zkevm-fixtures", "Directory holding the EF zkevm fixtures; enables the test/reference suites");
        const verifier_system = b.option(std.Build.LazyPath, "verifier-system", "Path to the generated Zig verifier system file (defaults to verifier_ray's devmode_system)");
        return .{
            .target = target,
            .optimize = optimize,
            .crypto = common.CryptoOptions.parse(b),
            .host_tools = host_tools,
            .zkevm_fixtures = zkevm_fixtures,
            .verifier_system = verifier_system,
            .host_target = b.resolveTargetQuery(.{}),
        };
    }
};

/// What the sources of the package import by name, for one target.
const Deps = struct {
    guest_common: *std.Build.Module,
    core_serde: *std.Build.Module,
    zkvm_calls: *std.Build.Module,
    lineth_da: *std.Build.Dependency,
    lineth_recursion: *std.Build.Dependency,
    /// Imports of the package module (`src/root.zig`).
    package: []const Import,

    /// `host_tools` also builds the test-side modules `lineth_da` exposes to its consumers.
    fn init(
        b: *std.Build,
        target: std.Build.ResolvedTarget,
        optimize: std.lang.Optimize,
        host_tools: bool,
        verifier_system: ?std.Build.LazyPath,
    ) Deps {
        const guest_common = b.dependency("guest_common", .{ .target = target, .optimize = optimize });
        const lineth_da = b.dependency("lineth_da", .{ .target = target, .optimize = optimize, .@"host-tools" = host_tools });
        const lineth_recursion = if (verifier_system) |path|
            b.dependency("lineth_recursion", .{ .target = target, .optimize = optimize, .@"host-tools" = host_tools, .@"verifier-system" = path })
        else
            b.dependency("lineth_recursion", .{ .target = target, .optimize = optimize, .@"host-tools" = host_tools });
        // The same instance `lineth_da` and `guest_common` import, so one compilation holds the module once.
        const zkvm_calls = common.zkvmAbi(b, target).module("zkvm_calls");
        return .{
            .guest_common = guest_common.module("guest_common"),
            .core_serde = guest_common.module("core_serde"),
            .zkvm_calls = zkvm_calls,
            .lineth_da = lineth_da,
            .lineth_recursion = lineth_recursion,
            .package = b.allocator.dupe(Import, &.{
                .{ .name = "guest_common", .module = guest_common.module("guest_common") },
                .{ .name = "core_serde", .module = guest_common.module("core_serde") },
                .{ .name = "lineth_da", .module = lineth_da.module("lineth_da") },
                .{ .name = "zkvm_calls", .module = zkvm_calls },
                .{ .name = "lineth_recursion", .module = lineth_recursion.module("lineth_recursion") },
            }) catch @panic("OOM"),
        };
    }
};

/// The self-contained rv64im guest ELF (rollup statement, data-availability verification, crypto,
/// input I/O).
fn addGuestProgram(b: *std.Build, options: Options) void {
    const accelerators = common.acceleratorsDependency(b, options.target, options.optimize, options.crypto);
    const deps = Deps.init(b, options.target, options.optimize, false, options.verifier_system);
    const package = common.createPackageModule(b, options.target, options.optimize, deps.package);
    common.addGuest(b, .{
        .name = "rollup_guest",
        .target = options.target,
        .optimize = options.optimize,
        .imports = &.{
            .{ .name = "rollup", .module = package },
            .{ .name = "lineth_accelerators", .module = accelerators.module("lineth_accelerators") },
            .{ .name = "zkvm_provide", .module = accelerators.module("zkvm_provide") },
        },
        .code_model = .medium,
    });
}

/// What the native tests and tools of one optimize mode share: the modules they import.
const Host = struct {
    native: common.NativeOptions,

    /// A public host publishes its package as `rollup` and its test scenario as `scenario`, the
    /// modules a dependent package builds rollup requests with.
    const Visibility = enum { private, public };

    /// `fixtures` is the directory of the EF zkevm fixtures the `ef_fixtures` module names.
    fn init(
        b: *std.Build,
        target: std.Build.ResolvedTarget,
        optimize: std.lang.Optimize,
        fixtures: ?std.Build.LazyPath,
        verifier_system: ?std.Build.LazyPath,
        visibility: Visibility,
    ) Host {
        const deps = Deps.init(b, target, optimize, true, verifier_system);
        const package = module(b, visibility, "rollup", common.packageModuleOptions(b, target, optimize, deps.package));
        const da_support = deps.lineth_da.module("support");
        const zstd_encoder = deps.lineth_da.module("zstd_encoder");
        const ef_blocks = deps.lineth_da.module("ef_blocks");
        const paths = b.addOptions();
        if (fixtures) |dir| {
            paths.addOptionPathDirectory("amsterdam_blocks", dir.path(b, "blockchain_tests/for_amsterdam"));
        } else {
            paths.addOption([]const u8, "amsterdam_blocks", "");
        }
        paths.addOptionPath("linea_window", b.path("test/testdata/linea_mainnet_27434569_27434718.json.gz"));
        const ef_fixtures = paths.createModule();
        const sample_input = b.createModule(.{
            .root_source_file = b.path("test/support/sample_input.zig"),
            .target = target,
            .optimize = optimize,
            .imports = &.{
                .{ .name = "rollup", .module = package },
                .{ .name = "core_serde", .module = deps.core_serde },
                .{ .name = "guest_common", .module = deps.guest_common },
            },
        });
        const devmode_prover = deps.lineth_recursion.module("devmode_prover");
        const incompressible_blocks = b.createModule(.{
            .root_source_file = b.path("test/support/incompressible_blocks.zig"),
            .target = target,
            .optimize = optimize,
            .imports = &.{
                .{ .name = "ef_blocks", .module = ef_blocks },
                .{ .name = "lineth_da", .module = deps.lineth_da.module("lineth_da") },
                .{ .name = "zesu_executor", .module = deps.lineth_da.module("zesu_executor") },
            },
        });
        const scenario = module(b, visibility, "scenario", .{
            .root_source_file = b.path("test/support/scenario.zig"),
            .target = target,
            .optimize = optimize,
            .imports = &.{
                .{ .name = "rollup", .module = package },
                .{ .name = "core_serde", .module = deps.core_serde },
                .{ .name = "sample_input", .module = sample_input },
                .{ .name = "devmode_prover", .module = devmode_prover },
                .{ .name = "lineth_da", .module = deps.lineth_da.module("lineth_da") },
                .{ .name = "da_support", .module = da_support },
                .{ .name = "zstd_encoder", .module = zstd_encoder },
                .{ .name = "ef_blocks", .module = ef_blocks },
                .{ .name = "ef_fixtures", .module = ef_fixtures },
                .{ .name = "incompressible_blocks", .module = incompressible_blocks },
            },
        });
        return .{
            // Tests run on the native host: a freestanding riscv64 target has no OS to run a
            // `std.testing` binary against.
            .native = .{
                .target = target,
                .optimize = optimize,
                .imports = b.allocator.dupe(Import, &.{
                    .{ .name = "rollup", .module = package },
                    .{ .name = "core_serde", .module = deps.core_serde },
                    .{ .name = "guest_common", .module = deps.guest_common },
                    .{ .name = "lineth_da", .module = deps.lineth_da.module("lineth_da") },
                    .{ .name = "zesu_executor", .module = deps.lineth_da.module("zesu_executor") },
                    .{ .name = "sample_input", .module = sample_input },
                    .{ .name = "scenario", .module = scenario },
                    .{ .name = "devmode_prover", .module = devmode_prover },
                    .{ .name = "ef_blocks", .module = ef_blocks },
                    .{ .name = "ef_fixtures", .module = ef_fixtures },
                    .{ .name = "zkvm_calls", .module = deps.zkvm_calls },
                }) catch @panic("OOM"),
            },
        };
    }
};

fn module(b: *std.Build, visibility: Host.Visibility, name: []const u8, options: std.Build.Module.CreateOptions) *std.Build.Module {
    return switch (visibility) {
        .public => b.addModule(name, options),
        .private => b.createModule(options),
    };
}

/// Every `tools/*.zig` executable. `gen_fixture` runs the statement and `fetch_blocks` recovers
/// senders; both link the host crypto provider.
fn addHostTools(b: *std.Build, host: Host, crypto: common.HostCrypto) Tools {
    const tools = common.addTools(b, host.native, .{});
    crypto.link(tools.get("gen_fixture").?);
    crypto.link(tools.get("fetch_blocks").?);
    return tools;
}

/// The `test/*_test.zig` suites, and with `-Dzkevm-fixtures` the `test/reference/*_test.zig` suites
/// over the Amsterdam blocks of the EF zkevm fixtures. The reference suites are compiled optimized:
/// the corpus is gigabytes of JSON.
fn addHostTests(b: *std.Build, options: Options, unit: Host, crypto: common.HostCrypto) void {
    const test_step = b.step("test", "Run native Zig tests for the rollup guest");
    crypto.linkAll(common.addTests(b, test_step, unit.native, .{}));

    const fixtures = options.zkevm_fixtures orelse {
        if (b.pkg_hash.len == 0) std.log.warn("test/reference skipped: pass -Dzkevm-fixtures=<dir> (`make test` does)", .{});
        return;
    };
    const reference = Host.init(b, options.host_target, .safe, fixtures, options.verifier_system, .private);
    crypto.linkAll(common.addTests(b, test_step, reference.native, .{ .dir = "test/reference" }));
}

/// Runs `gen_fixture` with the arguments after `--`.
fn addFixtureStep(b: *std.Build, tools: Tools) void {
    const gen_fixture = b.addRunArtifact(tools.get("gen_fixture").?);
    gen_fixture.addPassthruArgs();
    b.step("gen-fixture", "Write a sample RollupProofPrivateInput and its expected output to the paths after `--`").dependOn(&gen_fixture.step);
}

/// Runs `fetch_blocks` with the arguments after `--`.
fn addFetchBlocksStep(b: *std.Build, tools: Tools) void {
    const fetch_blocks = b.addRunArtifact(tools.get("fetch_blocks").?);
    fetch_blocks.addPassthruArgs();
    b.step("fetch-blocks", "Fetch a block window from a JSON-RPC endpoint into the dataset file given by the arguments after `--`").dependOn(&fetch_blocks.step);
}

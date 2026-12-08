const std = @import("std");
const common = @import("build_common");

const Import = std.Build.Module.Import;
const Compile = std.Build.Step.Compile;
const Tools = std.StringHashMap(*Compile);

/// The EVM forks a guest binary can be compiled for.
const Fork = enum { osaka, amsterdam };

pub fn build(b: *std.Build) void {
    common.requireZigVersion();

    const options = Options.parse(b);
    addGuestProgram(b, options);
    if (!options.host_tools) return;

    const host = Host.init(b, options) orelse return;
    const tools = addHostTools(b, host);
    addWrapSteps(b, tools);
    common.addZkcSmokeStep(b, host.native.target, host.native.optimize);
    addRunnerSteps(b, tools);
    addHostTests(b, host, options);
    addReferenceSteps(b, tools, options);
}

/// Every `-D` option of this package, read once.
const Options = struct {
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    crypto: common.CryptoOptions,
    fork: Fork,
    /// Directory holding the EF zkevm fixtures; its `blockchain_tests/` is the corpus.
    zkevm_fixtures: ?std.Build.LazyPath,
    /// The Linea mainnet window input; enables the test/mainnet suites.
    mainnet_window: ?std.Build.LazyPath,
    host_tools: bool,

    fn parse(b: *std.Build) Options {
        // All guests target the same freestanding rv64im profile.
        const target = common.standardGuestTarget(b);
        const optimize = common.standardGuestOptimize(b);
        const fork = b.option(Fork, "fork", "EVM fork the guest executes (default: osaka)") orelse .osaka;
        const zkevm_fixtures = b.option(std.Build.LazyPath, "zkevm-fixtures", "Directory holding the EF zkevm fixtures; enables the corpus suites and reference steps");
        const mainnet_window = b.option(std.Build.LazyPath, "mainnet-window", "The Linea mainnet window input (.ssz); enables the test/mainnet suites");
        const host_tools = b.option(bool, "host-tools", "Build native test and helper targets") orelse false;
        return .{
            .target = target,
            .optimize = optimize,
            .crypto = common.CryptoOptions.parse(b),
            .fork = fork,
            .zkevm_fixtures = zkevm_fixtures,
            .mainnet_window = mainnet_window,
            .host_tools = host_tools,
        };
    }
};

/// The self-contained rv64im guest ELF (execution, crypto, accelerators, input I/O).
fn addGuestProgram(b: *std.Build, options: Options) void {
    const zesu = b.dependency("zesu", .{
        .target = options.target,
        .optimize = options.optimize,
        .@"crypto-backend" = .@"extern",
    });
    const accelerators = common.acceleratorsDependency(b, options.target, options.optimize, options.crypto);
    const deps = Deps.init(b, options.target, options.optimize, options.fork, zesu, accelerators);

    const package = common.createPackageModule(b, options.target, options.optimize, deps.package);
    common.addGuest(b, .{
        .name = "evm_execution_guest",
        .target = options.target,
        .optimize = options.optimize,
        .imports = &.{
            .{ .name = "l2_execution", .module = package },
            .{ .name = "core_serde", .module = deps.core_serde },
            .{ .name = "lineth_zkvm_accel", .module = accelerators.module("lineth_accelerators") },
            .{ .name = "zkvm_provide", .module = accelerators.module("zkvm_provide") },
        },
        .code_model = .medium,
    });
}

/// What native tests and tools share: build settings, the host crypto provider, the support module and the test step.
const Host = struct {
    native: common.NativeOptions,
    crypto: common.HostCrypto,
    zesu: *std.Build.Dependency,
    support: *std.Build.Module,
    test_step: *std.Build.Step,

    /// Null until the Constantine archive exists: it is fetched on demand and the build reruns once it is.
    fn init(b: *std.Build, options: Options) ?Host {
        const optimize = options.optimize;
        // Baseline CPU, not the build host's: `l2_execution_runner` ships in the prover-ray image,
        // so host-specific extensions (e.g. AVX-512 on the build machine) would SIGILL on older
        // or emulated (Rosetta) x86_64 hosts.
        const target = b.resolveTargetQuery(.{ .cpu_model = .baseline });
        const accelerators = common.acceleratorsDependency(b, target, optimize, options.crypto.native());
        const crypto = common.HostCrypto.init(b, accelerators) orelse return null;
        const zlob = b.lazyDependency("zlob", .{ .target = target, .optimize = optimize }) orelse
            @panic("zlob dependency is required for native test and helper targets");
        const zesu = b.dependency("zesu", .{
            .target = target,
            .optimize = optimize,
            .@"crypto-backend" = .@"extern",
        });
        const deps = Deps.init(b, target, optimize, options.fork, zesu, accelerators);
        const package = common.createPackageModule(b, target, optimize, deps.package);
        const zkc = common.zkcModule(b, target, optimize);
        const support = supportModule(b, target, optimize, deps, package, zlob, zkc);

        const test_step = b.step("test", "Run native Zig unit tests for the EVM execution guest");
        return .{
            // Tests run on the native host: a freestanding riscv64 target has no OS to run a
            // `std.testing` binary against.
            .native = .{
                .target = target,
                .optimize = optimize,
                .imports = concatImports(b, &.{ &deps.zesu, &.{
                    .{ .name = "l2_execution", .module = package },
                    .{ .name = "core_serde", .module = deps.core_serde },
                    .{ .name = "guest_crypto", .module = accelerators.module("guest_crypto") },
                    .{ .name = "secp256k1_std", .module = accelerators.module("secp256k1_std") },
                    .{ .name = "support", .module = support },
                    .{ .name = "zkc", .module = zkc },
                    .{ .name = "zlob", .module = zlob.module("zlob") },
                } }),
            },
            .crypto = crypto,
            .zesu = zesu,
            .support = support,
            .test_step = test_step,
        };
    }
};

/// The `test/support` helpers shared by the suites and tools.
fn supportModule(
    b: *std.Build,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    deps: Deps,
    package: *std.Build.Module,
    zlob: *std.Build.Dependency,
    zkc: *std.Build.Module,
) *std.Build.Module {
    const support = b.createModule(.{
        .root_source_file = b.path("test/support/root.zig"),
        .target = target,
        .optimize = optimize,
        .imports = concatImports(b, &.{ &deps.zesu, &.{
            .{ .name = "l2_execution", .module = package },
            .{ .name = "core_serde", .module = deps.core_serde },
            .{ .name = "guest_crypto", .module = deps.accelerators.module("guest_crypto") },
            .{ .name = "zkc", .module = zkc },
            .{ .name = "zlob", .module = zlob.module("zlob") },
        } }),
    });
    // Lazy: fetched when the helpers are built. The module is named "ssz.zig" (the dependency's own
    // b.addModule argument).
    if (b.lazyDependency("ssz", .{ .target = target, .optimize = optimize })) |ssz| {
        support.addImport("ssz", ssz.module("ssz.zig"));
    }
    return support;
}

/// Builds every `tools/*.zig` executable, each linked against the host crypto provider.
fn addHostTools(b: *std.Build, host: Host) Tools {
    const tools = common.addTools(b, host.native, .{});
    host.crypto.linkAll(tools);
    return tools;
}

/// Installs `l2_execution_wrap` beside the guest ELF and adds its run step. The tool wraps a vanilla
/// EF stateless-input .ssz into an extended input (zero l2MessageServiceAddress -> bridge
/// suppression) for hand-feeding one corpus input to the guest ELF under zkc.
fn addWrapSteps(b: *std.Build, tools: Tools) void {
    const wrap = tools.get("l2_execution_wrap").?;
    b.installArtifact(wrap);
    addRunStep(b, wrap, "l2-execution-wrap", "Run the native l2_execution_wrap tool (vanilla .ssz -> extended .ssz)");
}

/// Adds `install-runner` (the native runner for the prover image, also part of the default install)
/// and the `l2-execution-runner` run step. The runner takes an arbitrary extended-input file, so it
/// does not depend on the EF fixtures.
fn addRunnerSteps(b: *std.Build, tools: Tools) void {
    const runner = tools.get("l2_execution_runner").?;
    const install = b.addInstallArtifact(runner, .{});
    b.getInstallStep().dependOn(&install.step);
    b.step("install-runner", "Install the native runner for the prover image").dependOn(&install.step);
    addRunStep(b, runner, "l2-execution-runner", "Run the native l2_execution_runner (SSZ extended-input file -> SSZ/JSON output on stdout)");
    addRunStep(b, tools.get("refork_input").?, "refork-input", "Rewrite an extended input into one of this build's fork (input.ssz output.ssz)");
}

/// A named step running `exe` with the arguments after `--`.
fn addRunStep(b: *std.Build, exe: *Compile, name: []const u8, description: []const u8) void {
    const run = b.addRunArtifact(exe);
    run.addPassthruArgs();
    b.step(name, description).dependOn(&run.step);
}

/// The `test/*_test.zig` suites and the support root's own tests, with the corpus fixtures they embed.
fn addHostTests(b: *std.Build, host: Host, options: Options) void {
    const suites = common.addTests(b, host.test_step, host.native, .{});
    host.crypto.linkAll(suites);
    host.crypto.linkAll(common.addTests(b, host.test_step, host.native, .{ .dir = "test/support", .suffix = "root.zig" }));
    const guest_crypto_tests = suites.get("test/guest_crypto_test.zig").?;
    guest_crypto_tests.root_module.addImport("zkvm_abi", common.zkvmAbi(b, host.native.target).module("zkvm_abi"));
    addCryptoVectors(b, host.zesu, guest_crypto_tests);
    addCorpusTests(b, host, options);
    addMainnetTests(b, host, options);
}

/// The suites under test/mainnet/ run Linea mainnet Osaka blocks, the input `-Dmainnet-window` names
/// (`make test` fetches it); they register for the Osaka guest under `test`.
fn addMainnetTests(b: *std.Build, host: Host, options: Options) void {
    if (options.fork != .osaka) return;
    const window = options.mainnet_window orelse {
        std.log.warn("test/mainnet skipped: pass -Dmainnet-window=<file> (`make test` does)", .{});
        return;
    };
    const suites = common.addTests(b, host.test_step, host.native, .{ .dir = "test/mainnet" });
    host.crypto.linkAll(suites);
    var it = suites.valueIterator();
    while (it.next()) |suite| suite.*.root_module.addAnonymousImport("linea_mainnet_window.ssz", .{ .root_source_file = window });
}

/// The suites under test/corpus/ read EF zkevm corpus vectors, which are Amsterdam blocks; they
/// register for the Amsterdam guest when `-Dzkevm-fixtures` is given, under `test-corpus` alone and
/// under `test` with every other suite.
fn addCorpusTests(b: *std.Build, host: Host, options: Options) void {
    const corpus_step = b.step("test-corpus", "Run the native suites over EF zkevm corpus vectors (needs -Dfork=amsterdam -Dzkevm-fixtures=<dir>)");
    if (options.fork != .amsterdam) {
        corpus_step.dependOn(&b.addFail("test-corpus needs -Dfork=amsterdam: the EF zkevm corpus holds Amsterdam blocks").step);
        return;
    }
    const fixtures = options.zkevm_fixtures orelse {
        std.log.warn("test/corpus skipped: pass -Dzkevm-fixtures=<dir> (`make test` does)", .{});
        corpus_step.dependOn(&b.addFail("test-corpus needs -Dzkevm-fixtures=<dir>; use `make -C riscv-guests/l2_execution test`").step);
        return;
    };
    embedFixtures(b, host.support, fixtures);
    host.crypto.linkAll(common.addTests(b, corpus_step, host.native, .{ .dir = "test/corpus" }));
    host.test_step.dependOn(corpus_step);
}

/// Embeds two corpus vectors straight from the fixtures directory (no committed copy). The empty-block
/// vector has no transactions, so only keccak is exercised of the native crypto backend.
fn embedFixtures(b: *std.Build, support: *std.Build.Module, fixtures: std.Build.LazyPath) void {
    support.addAnonymousImport("zkevm_stateless_block.json", .{
        .root_source_file = fixtures.path(b, "blockchain_tests/for_amsterdam/amsterdam/eip7928_block_level_access_lists/block_access_lists/bal_empty_block_no_coinbase.json"),
    });
    support.addAnonymousImport("slotnum_distinct_per_block.json", .{
        .root_source_file = fixtures.path(b, "blockchain_tests/for_amsterdam/amsterdam/eip7843_slotnum/slotnum/slotnum_distinct_per_block.json"),
    });
}

/// Embeds the guest_crypto vectors as `<file stem>_csv`: zesu's EIP-196/197/2537 testdata (CSV:
/// input,result,gas,notes; hex without 0x; empty notes = success row) and this package's own
/// ecrecover vectors.
fn addCryptoVectors(b: *std.Build, zesu: *std.Build.Dependency, guest_crypto_tests: *Compile) void {
    for (common.filesIn(zesu.builder, "src/evm/precompile/testdata", ".csv")) |csv| {
        guest_crypto_tests.root_module.addAnonymousImport(b.fmt("{s}_csv", .{std.fs.path.stem(csv)}), .{
            .root_source_file = zesu.path(csv),
        });
    }
    for (common.filesIn(b, "test/testdata", ".csv")) |csv| {
        guest_crypto_tests.root_module.addAnonymousImport(b.fmt("{s}_csv", .{std.fs.path.stem(csv)}), .{
            .root_source_file = b.path(csv),
        });
    }
}

/// The reference tests over the EF corpus, `extended-vanilla` and `reference-test-zkc`. The corpus
/// holds Amsterdam blocks: without `-Dfork=amsterdam` and `-Dzkevm-fixtures` both steps fail with
/// the flags to pass.
fn addReferenceSteps(b: *std.Build, tools: Tools, options: Options) void {
    const extended_step = b.step("extended-vanilla", "Reference-test guard: assert the dummy-wrapped extended guest (runL2Execution) agrees with the EF fixture's own expected validity over EF zkevm fixtures");
    const zkc_step = b.step("reference-test-zkc", "Run the EF zkevm corpus through the guest ELF under zkc (needs zkc+go on PATH)");
    const fixtures = (if (options.fork == .amsterdam) options.zkevm_fixtures else null) orelse {
        const fail = b.addFail("needs -Dfork=amsterdam -Dzkevm-fixtures=<dir>; use `make -C riscv-guests/l2_execution reference-test` (or reference-test-zkc)");
        extended_step.dependOn(&fail.step);
        zkc_step.dependOn(&fail.step);
        return;
    };
    const corpus = fixtures.path(b, "blockchain_tests");

    // The dummy-wrapped extended input must get the fixture's own validity verdict from
    // `l2_execution.runL2Execution`; that one comparison exercises the delegated execution seam
    // end to end. Extra arguments after `--`, e.g. `-- --fork Amsterdam --limit 300`.
    const extended = b.addRunArtifact(tools.get("extended_vanilla_runner").?);
    extended.addDirectoryArg2(corpus, .{});
    extended.addPassthruArgs();
    extended_step.dependOn(&extended.step);

    // The corpus through the installed guest ELF under zkc (needs zkc and go on PATH).
    const zkc = b.addRunArtifact(tools.get("zkc_reference_runner").?);
    zkc.addDirectoryArg2(corpus, .{});
    zkc.addArg("--install-prefix");
    zkc.addDirectoryArg2(b.graph.path(.install_prefix, ""), .{});
    zkc.addArg("--makefile");
    zkc.addFileArg2(b.path("../../arithmetization/src/test/Makefile"), .{});
    zkc.addPassthruArgs();
    zkc.step.dependOn(b.getInstallStep());
    zkc_step.dependOn(&zkc.step);
}

/// What l2_execution's source files import by name, for one target.
const Deps = struct {
    /// zesu's exposed modules under the `zesu_*` names the sources use.
    zesu: [12]Import,
    core_serde: *std.Build.Module,
    accelerators: *std.Build.Dependency,
    /// Imports of the package module (`src/root.zig`).
    package: []const Import,

    fn init(
        b: *std.Build,
        target: std.Build.ResolvedTarget,
        optimize: std.lang.Optimize,
        fork: Fork,
        zesu_dep: *std.Build.Dependency,
        accelerators: *std.Build.Dependency,
    ) Deps {
        const guest_fork = b.addOptions();
        guest_fork.addOption(Fork, "fork", fork);
        const zesu = zesuImports(zesu_dep);
        const guest_common = b.dependency("guest_common", .{ .target = target, .optimize = optimize });
        const core_serde = guest_common.module("core_serde");
        // The instance `guest_common` imports, so one compilation holds the module once.
        const zkvm_calls = common.zkvmAbi(b, target).module("zkvm_calls");
        return .{
            .zesu = zesu,
            .core_serde = core_serde,
            .accelerators = accelerators,
            .package = concatImports(b, &.{ &zesu, &.{
                .{ .name = "guest_common", .module = guest_common.module("guest_common") },
                .{ .name = "core_serde", .module = core_serde },
                .{ .name = "zkvm_calls", .module = zkvm_calls },
                .{ .name = "guest_fork", .module = guest_fork.createModule() },
            } }),
        };
    }
};

/// Pull zesu's exposed modules by name. Which crypto backend zesu uses is selected inside zesu by
/// target (freestanding leaves zkvm_* extern; native links real crypto) — that's zesu's concern.
fn zesuImports(zesu: *std.Build.Dependency) [12]Import {
    return .{
        .{ .name = "zesu_allocator", .module = zesu.module("zesu_allocator") },
        .{ .name = "zesu_executor", .module = zesu.module("executor") },
        .{ .name = "zesu_ssz_decode", .module = zesu.module("ssz_decode") },
        .{ .name = "zesu_ssz_output", .module = zesu.module("ssz_output") },
        .{ .name = "zesu_primitives", .module = zesu.module("primitives") },
        .{ .name = "zesu_mpt", .module = zesu.module("mpt") },
        .{ .name = "zesu_db", .module = zesu.module("db") },
        .{ .name = "zesu_context", .module = zesu.module("context") },
        .{ .name = "zesu_input", .module = zesu.module("input") },
        .{ .name = "zesu_hardfork", .module = zesu.module("hardfork") },
        .{ .name = "zesu_rlp_decode", .module = zesu.module("rlp_decode") },
        .{ .name = "zesu_block_rlp_size", .module = zesu.module("block_rlp_size") },
    };
}

fn concatImports(b: *std.Build, parts: []const []const Import) []const Import {
    return std.mem.concat(b.allocator, Import, parts) catch @panic("OOM");
}

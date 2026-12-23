const std = @import("std");
const common = @import("build_common");

pub fn build(b: *std.Build) void {
    common.requireZigVersion();

    // All guests target the same freestanding rv64im profile.
    const target = common.standardGuestTarget(b);
    const optimize = common.standardGuestOptimize(b);
    const host_tools = b.option(bool, "host-tools", "Build the devmode prover and the native tests") orelse false;
    const verifier_system = b.option(
        std.Build.LazyPath,
        "verifier-system",
        "Path to the generated Zig verifier system file (defaults to verifier_ray's devmode_system)",
    );

    const verifier_ray = verifierRay(b, target, optimize);
    _ = b.addModule("lineth_recursion", recursionModule(b, verifier_ray, verifier_system, target, optimize));
    if (!host_tools) return;

    const prover_paths = b.addOptions();
    prover_paths.addOptionPath("devmode_prove", addDevmodeProver(b));
    _ = b.addModule("devmode_prover", proverModule(b, verifier_ray, target, optimize, prover_paths));

    const native_target = b.resolveTargetQuery(.{});
    const native_verifier_ray = verifierRay(b, native_target, .debug);
    const test_step = b.step("test", "Run native Zig tests for the recursive verifier");
    _ = common.addTests(b, test_step, .{
        .target = native_target,
        .imports = &.{
            .{ .name = "lineth_recursion", .module = b.createModule(recursionModule(b, native_verifier_ray, verifier_system, native_target, .debug)) },
            .{ .name = "devmode_prover", .module = b.createModule(proverModule(b, native_verifier_ray, native_target, .debug, prover_paths)) },
        },
    }, .{});
}

/// The verifier of the zkVM guest is built for the R5 target with its pure-Zig Poseidon2; every
/// other target builds the verifier for the host. When `-Dverifier-system` is omitted, its
/// `devmode_system` module is the system this package verifies against.
fn verifierRay(b: *std.Build, target: std.Build.ResolvedTarget, optimize: std.lang.Optimize) *std.Build.Dependency {
    if (target.result.cpu.arch == .riscv64) {
        return b.dependency("verifier_ray", .{
            .target = target,
            .optimize = optimize,
            .r5 = true,
            .@"disable-accelerators" = true,
        });
    }
    return b.dependency("verifier_ray", .{ .target = target, .optimize = optimize });
}

fn verifierSystemModule(
    b: *std.Build,
    verifier_ray: *std.Build.Dependency,
    verifier_system: ?std.Build.LazyPath,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
) *std.Build.Module {
    if (verifier_system) |path| {
        return b.createModule(.{
            .root_source_file = path,
            .target = target,
            .optimize = optimize,
            .imports = &.{
                .{ .name = "verifier_ray", .module = verifier_ray.module("verifier_ray") },
            },
        });
    }
    return verifier_ray.module("devmode_system");
}

fn recursionModule(
    b: *std.Build,
    verifier_ray: *std.Build.Dependency,
    verifier_system: ?std.Build.LazyPath,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
) std.Build.Module.CreateOptions {
    return .{
        .root_source_file = b.path("src/root.zig"),
        .target = target,
        .optimize = optimize,
        .imports = b.allocator.dupe(std.Build.Module.Import, &.{
            .{ .name = "verifier_ray", .module = verifier_ray.module("verifier_ray") },
            .{ .name = "verifier_system", .module = verifierSystemModule(b, verifier_ray, verifier_system, target, optimize) },
        }) catch @panic("OOM"),
    };
}

fn proverModule(
    b: *std.Build,
    verifier_ray: *std.Build.Dependency,
    target: std.Build.ResolvedTarget,
    optimize: std.lang.Optimize,
    prover_paths: *std.Build.Step.Options,
) std.Build.Module.CreateOptions {
    return .{
        .root_source_file = b.path("test/support/devmode_prover.zig"),
        .target = target,
        .optimize = optimize,
        .imports = b.allocator.dupe(std.Build.Module.Import, &.{
            .{ .name = "prover_paths", .module = prover_paths.createModule() },
            .{ .name = "verifier_ray", .module = verifier_ray.module("verifier_ray") },
        }) catch @panic("OOM"),
    };
}

/// The devmode prover of verifier-ray (`cmd/devmode-proof`, run with `-prove`) built for the
/// host: the program the tests and tools hand the proofs they need to. `go` rebuilds it on every run
/// and caches what did not change.
fn addDevmodeProver(b: *std.Build) std.Build.LazyPath {
    const go = b.addSystemCommand(&.{ "go", "build", "-o" });
    const binary = go.addOutputFileArg2("devmode-proof", .{});
    go.addArg("./cmd/devmode-proof");
    go.setCwd(b.path("../../verifier-ray"));
    go.has_side_effects = true;
    return binary;
}

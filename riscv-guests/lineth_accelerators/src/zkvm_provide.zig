//! `zkvm_*` precompile providers for the freestanding guest.

const std = @import("std");
const abi = @import("zkvm_abi");
const lineth_accel = @import("lineth_zkvm_accel");
const zesu_crypto_backend = @import("zesu_crypto_backend");
const guest_crypto = @import("guest_crypto");
const secp256k1_std = @import("secp256k1_std");
const build_options = @import("build_options");

/// The providers keep no per-thread buffer for a signal stack.
pub const std_options: std.Options = .{ .signal_stack_size = null };

// The manifest: every symbol the headers declare, and where each comes from. Keccak is either the
// Lineth wrapper (prover-accelerated) or the standard zig keccak, selected at build time by
// -Dkeccak-accel; modexp/ripemd160/blake2f come from zesu_crypto_backend; secp256k1 is either
// secp256k1_std or guest_crypto, selected at build time by -Dsecp256k1-backend; the
// BLS12-381/KZG and bn254 come from guest_crypto.
comptime {
    provide("zkvm_keccak256", if (build_options.keccak_accel) lineth_accel.zkvm_keccak256 else keccak256);
    provide("zkvm_sha256", sha256);
    provide("zkvm_secp256k1_verify", secp256k1_verify);
    provide("zkvm_secp256k1_ecrecover", secp256k1_ecrecover);
    provide("zkvm_ripemd160", ripemd160);
    provide("zkvm_modexp", modexp);
    provide("zkvm_bn254_g1_add", bn254_g1_add);
    provide("zkvm_bn254_g1_mul", bn254_g1_mul);
    provide("zkvm_bn254_pairing", bn254_pairing);
    provide("zkvm_blake2f", blake2f);
    provide("zkvm_kzg_point_eval", kzg_point_eval);
    provide("lineth_zkvm_kzg_verify_blob_batch", kzg_verify_blob_batch);
    provide("zkvm_bls12_g1_add", bls12_g1_add);
    provide("zkvm_bls12_g1_msm", bls12_g1_msm);
    provide("zkvm_bls12_g2_add", bls12_g2_add);
    provide("zkvm_bls12_g2_msm", bls12_g2_msm);
    provide("zkvm_bls12_pairing", bls12_pairing);
    provide("zkvm_bls12_map_fp_to_g1", bls12_map_fp_to_g1);
    provide("zkvm_bls12_map_fp2_to_g2", bls12_map_fp2_to_g2);
    provide("zkvm_secp256r1_verify", secp256r1_verify);
    if (build_options.is_guest) {
        provide("write_output", lineth_accel.write_output);
        // Referenced by a Constantine archive built with CTT_EXTERN_FIELD_ACCEL (-Dctt-field-accel).
        provide("lineth_zkvm_field_op_256", lineth_accel.lineth_zkvm_field_op_256);
        provide("lineth_zkvm_field_op_384", lineth_accel.lineth_zkvm_field_op_384);
        // The symbols zesu's runtime expects beyond the interface.
        @export(&log, .{ .name = "zkvm_log" });
        @export(&abort, .{ .name = "zkvm_abort" });
        @export(&guest_allocator, .{ .name = "guest_allocator" });
    } else {
        // The one KZG context of a host process, for the code that proves with it.
        provide("lineth_zkvm_kzg_context", kzg_context);
    }
}

fn provide(comptime name: []const u8, comptime impl: anytype) void {
    lineth_accel.conforms(name, impl);
    @export(&impl, .{ .name = name });
}

/// The allocator behind the Constantine archive's C `malloc`/`free`, in `std.mem.Allocator`'s
/// pointer and vtable layout. Every allocation fails until the guest installs its heap with
/// `setAllocator`.
var guest_allocator: extern struct { ptr: *anyopaque, vtable: *const anyopaque } = .{
    .ptr = std.mem.Allocator.failing.ptr,
    .vtable = std.mem.Allocator.failing.vtable,
};

/// Installs the heap the Constantine archive allocates from.
pub fn setAllocator(allocator: std.mem.Allocator) void {
    guest_allocator = .{ .ptr = allocator.ptr, .vtable = allocator.vtable };
}

/// Builds the KZG trusted-setup context from the heap `setAllocator` installed. Called before any
/// other allocation, it takes the same first bytes of the heap whatever the input. False when the
/// heap refuses it.
pub fn initKzg() bool {
    return guest_crypto.initKzgContext();
}

const secp256k1 = switch (build_options.secp256k1_backend) {
    .std => secp256k1_std,
    .constantine => guest_crypto,
};

// Standard Zig keccak is selected by `-Dkeccak-accel=false`.
fn keccak256(data: [*c]const u8, len: usize, output: [*c]abi.zkvm_keccak256_hash) callconv(.c) abi.zkvm_status {
    std.crypto.hash.sha3.Keccak256.hash(data[0..len], &output.*.data, .{});
    return abi.ZKVM_EOK;
}
fn sha256(data: [*c]const u8, len: usize, output: [*c]abi.zkvm_sha256_hash) callconv(.c) abi.zkvm_status {
    std.crypto.hash.sha2.Sha256.hash(data[0..len], &output.*.data, .{});
    return abi.ZKVM_EOK;
}
fn ripemd160(data: [*c]const u8, len: usize, output: [*c]abi.zkvm_ripemd160_hash) callconv(.c) abi.zkvm_status {
    const hash = zesu_crypto_backend.ripemd160(data[0..len]);
    output.*.data = @splat(0);
    @memcpy(output.*.data[12..32], &hash);
    return abi.ZKVM_EOK;
}
fn secp256k1_ecrecover(msg: [*c]const abi.zkvm_secp256k1_hash, sig: [*c]const abi.zkvm_secp256k1_signature, recid: u8, output: [*c]abi.zkvm_secp256k1_pubkey) callconv(.c) abi.zkvm_status {
    return if (secp256k1.ecrecover(&msg.*.data, &sig.*.data, recid, &output.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn secp256k1_verify(msg: [*c]const abi.zkvm_secp256k1_hash, sig: [*c]const abi.zkvm_secp256k1_signature, pubkey: [*c]const abi.zkvm_secp256k1_pubkey, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    secp256k1.secp256k1Verify(&msg.*.data, &sig.*.data, &pubkey.*.data, verified);
    return abi.ZKVM_EOK;
}
fn secp256r1_verify(msg: [*c]const abi.zkvm_secp256r1_hash, sig: [*c]const abi.zkvm_secp256r1_signature, pubkey: [*c]const abi.zkvm_secp256r1_pubkey, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    verified.* = verifyP256(&msg.*.data, &sig.*.data, &pubkey.*.data) catch false;
    return abi.ZKVM_EOK;
}

/// P-256 ECDSA verify over a pre-hashed message, compact big-endian r‖s signature, and raw x‖y key.
fn verifyP256(msg: *const [32]u8, sig: *const [64]u8, pubkey: *const [64]u8) !bool {
    const P256 = std.crypto.ecc.P256;
    var sec1: [65]u8 = undefined;
    sec1[0] = 0x04;
    @memcpy(sec1[1..65], pubkey);
    const public_key = try P256.fromSec1(&sec1);
    const r = P256.scalar.Scalar.fromBytes(sig[0..32].*, .big) catch return false;
    const s = P256.scalar.Scalar.fromBytes(sig[32..64].*, .big) catch return false;
    if (r.isZero() or s.isZero()) return false;

    // EIP-7951 accepts message hashes that reduce to zero. Zig's generic ECDSA verifier rejects
    // those hashes, so compute the standard verification equation directly.
    const z = P256.scalar.Scalar.fromBytes48(@as([16]u8, @splat(0)) ++ msg.*, .big);
    const s_inv = s.invert();
    const scalar_1 = z.mul(s_inv).toBytes(.little);
    const scalar_2 = r.mul(s_inv).toBytes(.little);
    const point = if (z.isZero()) P256.identityElement else P256.basePoint.mulPublic(scalar_1, .little) catch return false;
    const sum = point.add(public_key.mulPublic(scalar_2, .little) catch return false);
    const x = sum.affineCoordinates().x.toBytes(.big);
    const computed_r = P256.scalar.Scalar.fromBytes48(@as([16]u8, @splat(0)) ++ x, .big);
    return r.equivalent(computed_r);
}
fn modexp(base: [*c]const u8, base_len: usize, exp: [*c]const u8, exp_len: usize, modulus: [*c]const u8, mod_len: usize, output: [*c]u8) callconv(.c) abi.zkvm_status {
    return if (zesu_crypto_backend.modexp(base[0..base_len], exp[0..exp_len], modulus[0..mod_len], output[0..mod_len])) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
// BN254 uses Constantine's EIP-196/197 raw layout directly.
fn bn254_g1_add(p1: [*c]const abi.zkvm_bn254_g1_point, p2: [*c]const abi.zkvm_bn254_g1_point, result: [*c]abi.zkvm_bn254_g1_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.bn254G1Add(&p1.*.data, &p2.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bn254_g1_mul(point: [*c]const abi.zkvm_bn254_g1_point, scalar: [*c]const abi.zkvm_bn254_scalar, result: [*c]abi.zkvm_bn254_g1_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.bn254G1Mul(&point.*.data, &scalar.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bn254_pairing(pairs: [*c]const abi.zkvm_bn254_pairing_pair, num_pairs: usize, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.bn254PairingCheck(pairs[0..num_pairs], verified)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn blake2f(rounds: u32, h: [*c]abi.zkvm_blake2f_state, m: [*c]const abi.zkvm_blake2f_message, t: [*c]const abi.zkvm_blake2f_offset, f: u8) callconv(.c) abi.zkvm_status {
    return if (zesu_crypto_backend.blake2f(rounds, &h.*.data, &m.*.data, &t.*.data, f)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn kzg_point_eval(commitment: [*c]const abi.zkvm_kzg_commitment, z: [*c]const abi.zkvm_kzg_field_element, y: [*c]const abi.zkvm_kzg_field_element, proof: [*c]const abi.zkvm_kzg_proof, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    // Verification uses the embedded KZG setup.
    verified.* = guest_crypto.kzgPointEvalVerify(&commitment.*.data, &z.*.data, &y.*.data, &proof.*.data);
    return abi.ZKVM_EOK;
}
fn kzg_verify_blob_batch(blobs: [*c]const u8, commitments: [*c]const abi.zkvm_kzg_commitment, proofs: [*c]const abi.zkvm_kzg_proof, n: usize, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    comptime std.debug.assert(@sizeOf(abi.zkvm_kzg_commitment) == 48 and @sizeOf(abi.zkvm_kzg_proof) == 48);
    const blob_array: [*]const [131072]u8 = @ptrCast(blobs);
    const commitment_bytes: []const [48]u8 = @ptrCast(commitments[0..n]);
    const proof_bytes: []const [48]u8 = @ptrCast(proofs[0..n]);
    verified.* = guest_crypto.kzgVerifyBlobBatch(blob_array[0..n], commitment_bytes, proof_bytes);
    return abi.ZKVM_EOK;
}
fn kzg_context() callconv(.c) ?*const anyopaque {
    return guest_crypto.kzgContext();
}
fn bls12_g1_add(p1: [*c]const abi.zkvm_bls12_381_g1_point, p2: [*c]const abi.zkvm_bls12_381_g1_point, result: [*c]abi.zkvm_bls12_381_g1_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.g1Add(&p1.*.data, &p2.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_g1_msm(pairs: [*c]const abi.zkvm_bls12_381_g1_msm_pair, num_pairs: usize, result: [*c]abi.zkvm_bls12_381_g1_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.g1Msm(pairs[0..num_pairs], &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_g2_add(p1: [*c]const abi.zkvm_bls12_381_g2_point, p2: [*c]const abi.zkvm_bls12_381_g2_point, result: [*c]abi.zkvm_bls12_381_g2_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.g2Add(&p1.*.data, &p2.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_g2_msm(pairs: [*c]const abi.zkvm_bls12_381_g2_msm_pair, num_pairs: usize, result: [*c]abi.zkvm_bls12_381_g2_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.g2Msm(pairs[0..num_pairs], &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_pairing(pairs: [*c]const abi.zkvm_bls12_381_pairing_pair, num_pairs: usize, verified: [*c]bool) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.pairingCheck(pairs[0..num_pairs], verified)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_map_fp_to_g1(field_element: [*c]const abi.zkvm_bls12_381_fp, result: [*c]abi.zkvm_bls12_381_g1_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.mapFpToG1(&field_element.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}
fn bls12_map_fp2_to_g2(field_element: [*c]const abi.zkvm_bls12_381_fp2, result: [*c]abi.zkvm_bls12_381_g2_point) callconv(.c) abi.zkvm_status {
    return if (guest_crypto.mapFp2ToG2(&field_element.*.data, &result.*.data)) abi.ZKVM_EOK else abi.ZKVM_EFAIL;
}

// `zkvm_log` stays a no-op because stdout is observable guest output.
fn log(level: u8, msg_ptr: [*]const u8, msg_len: usize) callconv(.c) void {
    _ = level;
    _ = msg_ptr;
    _ = msg_len;
}

fn abort() callconv(.c) noreturn {
    asm volatile ("ecall"
        :
        : [code] "{a0}" (1),
          [syscall] "{a7}" (93),
    );
    unreachable;
}

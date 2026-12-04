//! Slice-based calls over the zkVM C interface.

const abi = @import("zkvm_abi");

/// An EIP-4844 blob: 4096 field elements of 32 bytes.
pub const blob_len = 131072;
pub const KzgCommitment = abi.zkvm_kzg_commitment;
pub const KzgProof = abi.zkvm_kzg_proof;
/// The length of a compressed G1 point.
pub const commitment_len = @sizeOf(KzgCommitment);
pub const proof_len = @sizeOf(KzgProof);

pub fn keccak256(data: []const u8, output: *[32]u8) void {
    output.* = keccak256Digest(data);
}

pub fn keccak256Digest(data: []const u8) [32]u8 {
    var hash: abi.zkvm_keccak256_hash = undefined;
    _ = abi.zkvm_keccak256(data.ptr, data.len, &hash);
    return hash.data;
}

pub fn sha256(data: []const u8, output: *[32]u8) void {
    var hash: abi.zkvm_sha256_hash = undefined;
    _ = abi.zkvm_sha256(data.ptr, data.len, &hash);
    output.* = hash.data;
}

/// Whether every proof opens its commitment to its blob; false for batches of unequal lengths.
pub fn kzgVerifyBlobBatch(
    blobs: []const [blob_len]u8,
    commitments: []const KzgCommitment,
    proofs: []const KzgProof,
) bool {
    if (blobs.len != commitments.len or blobs.len != proofs.len) return false;
    var verified = false;
    const status = abi.lineth_zkvm_kzg_verify_blob_batch(@ptrCast(blobs.ptr), commitments.ptr, proofs.ptr, blobs.len, &verified);
    return status == abi.ZKVM_EOK and verified;
}

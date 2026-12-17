//! Exercises the NON-accelerated keccak. Importing `zkvm_provide` forces that export into this ELF; we then call it by its
//! C name. This keeps a single keccak-provider source shared by the production guest and these
//! tests. The accelerated path is covered separately by keccak_zkc.zig.
const lineth_accel = @import("lineth_zkvm_accel"); // hash type + zkvm_exit
const l2_accel = @import("zkvm_provide"); // defines (exports) the zkvm_* symbols

// Force zkvm_provide's comptime @export block to emit zkvm_keccak256 (and the other zkvm_* symbols)
// into this ELF, so the extern reference below resolves.
comptime {
    _ = l2_accel;
}

// The exported C-ABI keccak provider; resolved from zkvm_provide above.
extern fn zkvm_keccak256(data: [*c]const u8, len: usize, output: [*c]lineth_accel.zkvm_keccak256_hash) lineth_accel.zkvm_status;

export fn main() noreturn {
    // buf_* variables represent all-zeros inputs
    const buf_0 = [_]u8{};
    const buf_32: [32]u8 = @splat(0);
    const buf_64: [64]u8 = @splat(0);
    const buf_135: [135]u8 = @splat(0);
    const buf_136: [136]u8 = @splat(0);
    const buf_137: [137]u8 = @splat(0);

    // extract pointers to the inputs
    const data_0: [*c]const u8 = &buf_0;
    const data_32: [*c]const u8 = &buf_32;
    const data_64: [*c]const u8 = &buf_64;
    const data_135: [*c]const u8 = &buf_135;
    const data_136: [*c]const u8 = &buf_136;
    const data_137: [*c]const u8 = &buf_137;

    // pointer for writing output
    var output_hash: lineth_accel.zkvm_keccak256_hash = undefined;
    const output: [*c]lineth_accel.zkvm_keccak256_hash = &output_hash;

    _ = zkvm_keccak256(data_0, 0, output); // empty keccak
    _ = zkvm_keccak256(data_32, 32, output); // keccak of "00".repeat(32)
    _ = zkvm_keccak256(data_64, 64, output); // keccak of "00".repeat(64)
    _ = zkvm_keccak256(data_135, 135, output); // keccak of "00".repeat(135)
    _ = zkvm_keccak256(data_136, 136, output); // keccak of "00".repeat(136)
    _ = zkvm_keccak256(data_137, 137, output); // keccak of "00".repeat(137)

    // inputs:
    // 32: 0000000000000000000000000000000000000000000000000000000000000000
    // 64: 00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000
    // 135: 000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000
    // 136: 00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000
    // 137: 0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000
    //
    // hashes are discarded; for reference:
    // keccak( <empty> )          = c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470
    // keccak( "00".repeat(32) )  = 290decd9548b62a8d60345a988386fc84ba6bc95484008f6362f93160ef3e563
    // keccak( "00".repeat(64) )  = ad3228b676f7d3cd4284a5443f17f1962b36e491b30a40b2405849e597ba5fb5
    // keccak( "00".repeat(135) ) = 29e3704feeca7fb9ba229f0fa04d9b36449cf3ad6e1d85d9cfff3a10df9abc3e
    // keccak( "00".repeat(136) ) = 3a5912a7c5faa06ee4fe906253e339467a9ce87d533c65be3c15cb231cdb25f9
    // keccak( "00".repeat(137) ) = bee7fbb405cb0d91a8775e338c4a5e4b5d6b2d051f687fa942043cffdc73bd28

    lineth_accel.zkvm_exit(0);
}

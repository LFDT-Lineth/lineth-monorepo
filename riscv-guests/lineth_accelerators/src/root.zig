// Public surface of the zkVM wrapper package.
//
// The individual wrapper modules are kept private; their methods and types are
// re-exported flat here, so consumers call e.g. `lib.zkvm_keccak256` rather
// than `lib.keccak.zkvm_keccak256`.

const lineth_std = @import("std.zig");
const keccak = @import("keccak.zig");
const poseidon2 = @import("poseidon2.zig");
const io = @import("io.zig");
const conformance = @import("conformance.zig");

pub const conforms = conformance.conforms;

pub const zkvm_exit = lineth_std.zkvm_exit;
pub const panic = lineth_std.panic;

pub const zkvm_keccak256 = keccak.zkvm_keccak256;

pub const read_input = io.read_input;
pub const write_output = io.write_output;

pub const lineth_zkvm_poseidon2_permutation = poseidon2.lineth_zkvm_poseidon2_permutation;

comptime {
    conforms("zkvm_keccak256", zkvm_keccak256);
    conforms("lineth_zkvm_poseidon2_permutation", lineth_zkvm_poseidon2_permutation);
    conforms("read_input", read_input);
    conforms("write_output", write_output);
    conforms("zkvm_exit", zkvm_exit);
}

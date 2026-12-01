const abi = @import("zkvm_abi");
const lineth_std = @import("std.zig");

// https://github.com/eth-act/zkvm-standards/blob/282cd356c3a0498416bb0619f9c8a347ce9933fb/standards/c-interface-accelerators/zkvm_accelerators.h#L166
pub fn zkvm_keccak256(data: [*c]const u8, len: usize, output: [*c]abi.zkvm_keccak256_hash) callconv(.c) abi.zkvm_status {
    if (data == null or output == null) {
        lineth_std.panic();
    }

    // invoke custom opcode for keccak
    // opcode format: opcode(0x2b = custom-1) | funct3(0b000) | funct7(0b0000000) | rd(output_offset) | rs1(input_offset) | rs2(input_size)
    asm volatile (
        \\.insn r 0x2b, 0b000, 0b0000000, %[out], %[in], %[size]
        :
        : [out] "r" (@intFromPtr(output)),
          [in] "r" (@intFromPtr(data)),
          [size] "r" (len),
          // The opcode writes 32 bytes to *output through rd. output is passed as an integer
          // (@intFromPtr), so without this memory clobber the optimizer assumes the asm touches no
          // memory and may drop/reorder/stale-read the output buffer in the emitted ELF.
        : .{ .memory = true });
    return abi.ZKVM_EOK;
}

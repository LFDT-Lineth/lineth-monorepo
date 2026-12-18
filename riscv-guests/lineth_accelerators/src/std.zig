/// Halts guest execution and reports `code` to the host (0 = success, non-zero = failure).
pub fn zkvm_exit(code: u32) callconv(.c) noreturn {
    // no OS to return to, signal halt via ecall
    asm volatile (
        \\mv a0, %[code]
        \\li a7, 93
        \\ecall
        :
        : [code] "r" (code),
    );
    unreachable;
}

pub fn panic() noreturn {
    zkvm_exit(1);
}

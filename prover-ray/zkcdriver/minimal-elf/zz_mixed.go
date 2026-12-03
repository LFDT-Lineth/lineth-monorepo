package minimalelf

import "fmt"

// ZZMixedELF returns a minimal valid ELF64 RISC-V binary running n
// iterations of a loop that mixes a Fibonacci step, a multiplication, shifts,
// a store and a load, and then writes 32 bytes to guest_output (the Fibonacci
// value, then zeros): the shard system binds 32 output bytes as public inputs,
// so unlike [FibonacciELF] its shards prove. 13 instructions per iteration;
// for the GPU benchmarks of prover-ray, not a test vector.
func ZZMixedELF(n int) []byte {
	if n < 1 || n > memoryMaxN {
		panic(fmt.Sprintf("minimalelf: ZZMixedELF N=%d outside [1, %d]", n, memoryMaxN))
	}
	a := newAssembler()
	a.auipc(s0, 0) // s0 = fixed base (entry address)
	a.loadConst(t3, n)
	a.lui(t6, 1)
	a.add(t5, s0, t6)   // t5 = array base = s0 + 4096
	a.addi(t0, zero, 0) // fib a
	a.addi(t1, zero, 1) // fib b
	a.addi(t2, zero, 0) // i
	a.addi(a1, zero, 3) // multiplier
	a.label("loop")
	a.add(t4, t0, t1) // t = a + b
	a.addi(t0, t1, 0) // a = b
	a.addi(t1, t4, 0) // b = t
	a.mul(a2, t4, a1)
	a.slli(a3, a2, 7)
	a.srli(a3, a3, 3)
	a.xori(a3, a3, 0x55)
	a.sd(a3, t5, 0)
	a.ld(a4, t5, 0)
	a.add(t4, t4, a4)
	a.addi(t5, t5, 8)
	a.addi(t2, t2, 1)
	a.bne(t2, t3, "loop")

	a.sd(t0, s0, 768)
	a.addi(t1, s0, 768) // ptr
	a.addi(t2, zero, 32)
	a.writeOutput(t1, t2)
	a.addi(a0, zero, 0)
	a.addi(a7, zero, 93) // exit(0)
	a.ecall()
	return Make(DefaultEntryPoint, DefaultSectionAddr, a.bytes())
}

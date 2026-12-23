import {
  collectTraceCoverage,
  findMissingCoverage,
  OSAKA_OPCODES,
  OSAKA_PRECOMPILES,
  type TraceCoverage,
  type TraceStructLog,
} from "../evm-trace-coverage";

const call = (op: string, target: string, gas = "0x4e20"): TraceStructLog => ({
  op,
  // Bottom first: the target is the second item from the top, below the gas.
  stack: ["0x20", "0x0", "0x4", "0xa4", target, gas],
});

const fullCoverage = (): TraceCoverage => ({
  opcodes: new Set(OSAKA_OPCODES.values()),
  callTargets: new Set(OSAKA_PRECOMPILES.keys()),
});

describe("Osaka tables", () => {
  it("lists the 150 opcodes of the fork", () => {
    expect(OSAKA_OPCODES.size).toBe(150);
    expect(new Set(OSAKA_OPCODES.values()).size).toBe(150);
  });

  it("maps the bytes to the names Besu uses in its struct logs", () => {
    expect(OSAKA_OPCODES.get(0x1e)).toBe("CLZ");
    expect(OSAKA_OPCODES.get(0x20)).toBe("KECCAK256");
    expect(OSAKA_OPCODES.get(0x44)).toBe("PREVRANDAO");
    expect(OSAKA_OPCODES.get(0x5f)).toBe("PUSH0");
    expect(OSAKA_OPCODES.get(0x60)).toBe("PUSH1");
    expect(OSAKA_OPCODES.get(0x7f)).toBe("PUSH32");
    expect(OSAKA_OPCODES.get(0x80)).toBe("DUP1");
    expect(OSAKA_OPCODES.get(0x8f)).toBe("DUP16");
    expect(OSAKA_OPCODES.get(0x90)).toBe("SWAP1");
    expect(OSAKA_OPCODES.get(0x9f)).toBe("SWAP16");
    expect(OSAKA_OPCODES.get(0xa0)).toBe("LOG0");
    expect(OSAKA_OPCODES.get(0xa4)).toBe("LOG4");
    expect(OSAKA_OPCODES.get(0xfe)).toBe("INVALID");
    expect(OSAKA_OPCODES.get(0xff)).toBe("SELFDESTRUCT");
  });

  it("lists the 18 precompiles of the fork: 0x01 - 0x11 and 0x100", () => {
    expect(OSAKA_PRECOMPILES.size).toBe(18);
    for (let address = 1n; address <= 0x11n; address++) {
      expect(OSAKA_PRECOMPILES.has(address)).toBe(true);
    }
    expect(OSAKA_PRECOMPILES.has(0x100n)).toBe(true);
  });
});

describe("collectTraceCoverage", () => {
  it("collects the names of the executed opcodes across all the traces", () => {
    const coverage = collectTraceCoverage([
      [{ op: "PUSH1" }, { op: "ADD" }],
      [{ op: "ADD" }, { op: "INVALID" }],
    ]);

    expect([...coverage.opcodes].sort()).toEqual(["ADD", "INVALID", "PUSH1"]);
    expect(coverage.callTargets.size).toBe(0);
  });

  it.each(["CALL", "CALLCODE", "DELEGATECALL", "STATICCALL"])("reads the target of %s below the gas", (op) => {
    const coverage = collectTraceCoverage([[call(op, "0x3")]]);

    expect([...coverage.callTargets]).toEqual([3n]);
  });

  it("reads the stack as Besu prints it: hex without padding, address in lower case", () => {
    // Excerpt of a Besu v26.11.1 debug_traceCall of OpcodeOsakaTester.executeInvalidOpcode(): the STATICCALL to the
    // contract itself, then the INVALID that runs in the sub-call.
    const structLogs: TraceStructLog[] = [
      call("STATICCALL", "0x9a3dbca554e9f6b9257aaa24010da8377c57c17e"),
      { op: "INVALID", stack: ["0xb1ae6db0", "0x86"] },
    ];

    const coverage = collectTraceCoverage([structLogs]);

    expect(coverage.callTargets).toEqual(new Set([0x9a3dbca554e9f6b9257aaa24010da8377c57c17en]));
    expect(coverage.opcodes.has("INVALID")).toBe(true);
  });

  it("reads a stack of 32 byte words, and words without the 0x prefix", () => {
    const padded = `0x${"0".repeat(63)}9`;
    const bare = "a";

    const coverage = collectTraceCoverage([[call("STATICCALL", padded), call("CALL", bare)]]);

    expect(coverage.callTargets).toEqual(new Set([9n, 0xan]));
  });

  it("reads the target 0x100, the address of P256VERIFY", () => {
    const coverage = collectTraceCoverage([[call("STATICCALL", "0x100")]]);

    expect(coverage.callTargets).toEqual(new Set([0x100n]));
  });

  it("does not take a stack item as a call target for the other opcodes", () => {
    const coverage = collectTraceCoverage([[{ op: "SSTORE", stack: ["0x1", "0x2"] }, { op: "PUSH1" }]]);

    expect(coverage.callTargets.size).toBe(0);
  });

  it("skips a call whose stack is missing, too short or not hex", () => {
    const coverage = collectTraceCoverage([
      [{ op: "CALL" }, { op: "CALL", stack: ["0x1"] }, { op: "CALL", stack: ["zz", "0x4e20"] }],
    ]);

    expect(coverage.callTargets.size).toBe(0);
    expect(coverage.opcodes).toEqual(new Set(["CALL"]));
  });
});

describe("findMissingCoverage", () => {
  it("reports everything when nothing was executed", () => {
    const missing = findMissingCoverage(collectTraceCoverage([]));

    expect(missing.opcodes).toHaveLength(150);
    expect(missing.precompiles).toHaveLength(18);
  });

  it("reports nothing when everything was executed", () => {
    expect(findMissingCoverage(fullCoverage())).toEqual({ opcodes: [], precompiles: [] });
  });

  it("names the opcode that is missing, with its byte", () => {
    const coverage = fullCoverage();
    coverage.opcodes.delete("INVALID");

    expect(findMissingCoverage(coverage)).toEqual({ opcodes: ["INVALID (0xfe)"], precompiles: [] });
  });

  it("names the precompiles that are missing, with their address, in ascending order", () => {
    const coverage = fullCoverage();
    coverage.callTargets.delete(0x100n);
    coverage.callTargets.delete(0x3n);
    coverage.callTargets.delete(0x9n);

    expect(findMissingCoverage(coverage)).toEqual({
      opcodes: [],
      precompiles: ["RIPEMD-160 (0x03)", "BLAKE2F (0x09)", "P256VERIFY (0x100)"],
    });
  });

  it("is not fooled by a call to an address that is not a precompile", () => {
    const coverage = fullCoverage();
    coverage.callTargets.delete(0x8n);
    coverage.callTargets.add(0x55n);

    expect(findMissingCoverage(coverage).precompiles).toEqual(["BN254_PAIRING (0x08)"]);
  });
});

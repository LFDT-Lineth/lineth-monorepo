/**
 * Coverage of EVM opcodes and precompiles, computed from the struct logs of `debug_traceCall` / `debug_traceTransaction`.
 *
 * The tables below are the full list of the fork the stack runs (Osaka). They are NOT derived from the node: a fork
 * that adds an opcode or a precompile is not noticed until the tables are updated. The sizes asserted by the caller
 * (`OSAKA_OPCODES.size`, `OSAKA_PRECOMPILES.size`) are there to make that update a deliberate step.
 */

/** The part of a struct log entry that the coverage needs. Besu and geth both provide it. */
export type TraceStructLog = {
  op: string;
  /** Bottom of the stack first, so the top is the last element. Hex values, with or without a 0x prefix. */
  stack?: readonly string[];
};

export type TraceCoverage = {
  /** Names of the opcodes that were executed, as the node reports them. */
  opcodes: Set<string>;
  /** Targets of the CALL-family opcodes that were executed. */
  callTargets: Set<bigint>;
};

export type MissingCoverage = {
  opcodes: string[];
  precompiles: string[];
};

const FIXED_OSAKA_OPCODES: readonly (readonly [number, string])[] = [
  [0x00, "STOP"],
  [0x01, "ADD"],
  [0x02, "MUL"],
  [0x03, "SUB"],
  [0x04, "DIV"],
  [0x05, "SDIV"],
  [0x06, "MOD"],
  [0x07, "SMOD"],
  [0x08, "ADDMOD"],
  [0x09, "MULMOD"],
  [0x0a, "EXP"],
  [0x0b, "SIGNEXTEND"],
  [0x10, "LT"],
  [0x11, "GT"],
  [0x12, "SLT"],
  [0x13, "SGT"],
  [0x14, "EQ"],
  [0x15, "ISZERO"],
  [0x16, "AND"],
  [0x17, "OR"],
  [0x18, "XOR"],
  [0x19, "NOT"],
  [0x1a, "BYTE"],
  [0x1b, "SHL"],
  [0x1c, "SHR"],
  [0x1d, "SAR"],
  [0x1e, "CLZ"],
  [0x20, "KECCAK256"],
  [0x30, "ADDRESS"],
  [0x31, "BALANCE"],
  [0x32, "ORIGIN"],
  [0x33, "CALLER"],
  [0x34, "CALLVALUE"],
  [0x35, "CALLDATALOAD"],
  [0x36, "CALLDATASIZE"],
  [0x37, "CALLDATACOPY"],
  [0x38, "CODESIZE"],
  [0x39, "CODECOPY"],
  [0x3a, "GASPRICE"],
  [0x3b, "EXTCODESIZE"],
  [0x3c, "EXTCODECOPY"],
  [0x3d, "RETURNDATASIZE"],
  [0x3e, "RETURNDATACOPY"],
  [0x3f, "EXTCODEHASH"],
  [0x40, "BLOCKHASH"],
  [0x41, "COINBASE"],
  [0x42, "TIMESTAMP"],
  [0x43, "NUMBER"],
  [0x44, "PREVRANDAO"],
  [0x45, "GASLIMIT"],
  [0x46, "CHAINID"],
  [0x47, "SELFBALANCE"],
  [0x48, "BASEFEE"],
  [0x49, "BLOBHASH"],
  [0x4a, "BLOBBASEFEE"],
  [0x50, "POP"],
  [0x51, "MLOAD"],
  [0x52, "MSTORE"],
  [0x53, "MSTORE8"],
  [0x54, "SLOAD"],
  [0x55, "SSTORE"],
  [0x56, "JUMP"],
  [0x57, "JUMPI"],
  [0x58, "PC"],
  [0x59, "MSIZE"],
  [0x5a, "GAS"],
  [0x5b, "JUMPDEST"],
  [0x5c, "TLOAD"],
  [0x5d, "TSTORE"],
  [0x5e, "MCOPY"],
  [0xf0, "CREATE"],
  [0xf1, "CALL"],
  [0xf2, "CALLCODE"],
  [0xf3, "RETURN"],
  [0xf4, "DELEGATECALL"],
  [0xf5, "CREATE2"],
  [0xfa, "STATICCALL"],
  [0xfd, "REVERT"],
  [0xfe, "INVALID"],
  [0xff, "SELFDESTRUCT"],
];

function buildOsakaOpcodes(): ReadonlyMap<number, string> {
  const opcodes = new Map<number, string>(FIXED_OSAKA_OPCODES);

  for (let n = 0; n <= 32; n++) opcodes.set(0x5f + n, `PUSH${n}`);
  for (let n = 1; n <= 16; n++) opcodes.set(0x7f + n, `DUP${n}`);
  for (let n = 1; n <= 16; n++) opcodes.set(0x8f + n, `SWAP${n}`);
  for (let n = 0; n <= 4; n++) opcodes.set(0xa0 + n, `LOG${n}`);

  return opcodes;
}

/** Every Osaka opcode, by byte, with the name Besu gives it in its struct logs. 150 entries. */
export const OSAKA_OPCODES: ReadonlyMap<number, string> = buildOsakaOpcodes();

/** Every Osaka precompile, by address: 0x01 - 0x11 (legacy, KZG, BLS12-381) and 0x100 (P256VERIFY). 18 entries. */
export const OSAKA_PRECOMPILES: ReadonlyMap<bigint, string> = new Map<bigint, string>([
  [0x01n, "ECRECOVER"],
  [0x02n, "SHA2-256"],
  [0x03n, "RIPEMD-160"],
  [0x04n, "IDENTITY"],
  [0x05n, "MODEXP"],
  [0x06n, "BN254_ADD"],
  [0x07n, "BN254_MUL"],
  [0x08n, "BN254_PAIRING"],
  [0x09n, "BLAKE2F"],
  [0x0an, "POINT_EVALUATION"],
  [0x0bn, "BLS12_G1ADD"],
  [0x0cn, "BLS12_G1MSM"],
  [0x0dn, "BLS12_G2ADD"],
  [0x0en, "BLS12_G2MSM"],
  [0x0fn, "BLS12_PAIRING_CHECK"],
  [0x10n, "BLS12_MAP_FP_TO_G1"],
  [0x11n, "BLS12_MAP_FP2_TO_G2"],
  [0x100n, "P256VERIFY"],
]);

const CALL_FAMILY_OPCODES: ReadonlySet<string> = new Set(["CALL", "CALLCODE", "DELEGATECALL", "STATICCALL"]);

function parseStackWord(word: string): bigint | undefined {
  const hex = word.startsWith("0x") ? word.slice(2) : word;
  if (hex === "") return 0n;
  if (!/^[0-9a-fA-F]+$/.test(hex)) return undefined;
  return BigInt(`0x${hex}`);
}

/**
 * Collects what the given traces executed: the names of the opcodes, and the target of every CALL, CALLCODE,
 * DELEGATECALL and STATICCALL. Those four take (gas, address, ...) off the stack, so the target is its second item
 * from the top.
 */
export function collectTraceCoverage(traces: Iterable<readonly TraceStructLog[]>): TraceCoverage {
  const coverage: TraceCoverage = { opcodes: new Set(), callTargets: new Set() };

  for (const structLogs of traces) {
    for (const { op, stack } of structLogs) {
      coverage.opcodes.add(op);

      if (CALL_FAMILY_OPCODES.has(op) && stack !== undefined && stack.length >= 2) {
        const target = parseStackWord(stack[stack.length - 2]);
        if (target !== undefined) coverage.callTargets.add(target);
      }
    }
  }

  return coverage;
}

const hexByte = (byte: number) => `0x${byte.toString(16).padStart(2, "0")}`;

/** What of the Osaka opcodes and precompiles the coverage does not contain, in ascending order. */
export function findMissingCoverage(coverage: TraceCoverage): MissingCoverage {
  const opcodes = [...OSAKA_OPCODES.entries()]
    .filter(([, name]) => !coverage.opcodes.has(name))
    .sort(([a], [b]) => a - b)
    .map(([byte, name]) => `${name} (${hexByte(byte)})`);

  const precompiles = [...OSAKA_PRECOMPILES.entries()]
    .filter(([address]) => !coverage.callTargets.has(address))
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([address, name]) => `${name} (0x${address.toString(16).padStart(2, "0")})`);

  return { opcodes, precompiles };
}

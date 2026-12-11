# contract-fixtures

Test fixtures for the L1 rollup contract, computed by the prover-ray code.
Test use only: the proofs are devmode proofs and prove nothing.

It is the RISC-V counterpart of the legacy prover's
`prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh`. The
fixtures are regenerated from the current code, so a contract test that loads
them fails when the prover and the contract stop agreeing on a byte.

## What is real and what is not

| Value | Source |
|---|---|
| Blob payloads, block hashes, rolling hashes, roots, program VKs | random, from the scenario's seed |
| Blob KZG commitment and proof, versioned hash | computed (`go-eth-kzg`) |
| Data rolling hash | computed: `keccak256(parent ‖ chunkHash)` (rollup_spec `DataRollingHashWitness`) |
| Chain-configuration hash | computed: rollup_spec `ChainConfig.hash` |
| Public-input hash | computed by `backend.AggregationPublicInputHash` |
| Proof | devmode gnark PLONK proof (`backend/devmode`) of the two L1 public inputs: the public-input hash and the aggregation program VK |
| Verifier | the devmode circuit's verifying key, exported as Solidity |

Every fixture except the proof bytes is the same on every run.

## Use

From `prover-ray/`:

```sh
sh cmd/contract-fixtures/autoupdate.sh
```

This writes `contracts/test/hardhat/_testData/riscv/`:
- one directory per scenario in `scenarios/`, with `chain-configuration.json` and one numbered file per step;
- `TestPlonkVerifierRiscVDev.sol`, the verifier that accepts the proofs.

## Scenarios

A scenario is a seed, a chain configuration, the aggregation program VK, the
last finalized state, and ordered steps: `submitBlobs`, `submitCalldata`, or
`finalize`. A finalization covers everything submitted since the previous
one. Values the contract checks for continuity are carried from step to step.
See `scenario.go` for the fields.

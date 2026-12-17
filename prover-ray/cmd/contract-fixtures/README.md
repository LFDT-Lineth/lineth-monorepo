# contract-fixtures: test data for the RISC-V L1 rollup contract

The RISC-V counterpart of the legacy
`prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh` (issue #4830). It
writes the inputs the L1 rollup contract's tests replay: data submissions (blobs or
calldata), finalizations with a proof, the state to start from, and a dev PLONK verifier
that accepts those proofs. `pnpm test` and `coverage` in `contracts/` run it first, and
`contracts/test/hardhat/rollup/LinethRollup/RiscVFixtures.ts` replays every scenario, so a
contract test fails as soon as the contract and the prover stop agreeing on a byte.

Test use only: the proofs are dev proofs and prove nothing.

## How it works

```
scenarios/NN-name.json ──► contract-fixtures (Go) ──► contracts/test/hardhat/_testData/riscv/NN-name/*.json
  (the shape of each step)      │                     contracts/src/_testing/unit/verifiers/TestPlonkVerifierRiscVDev.sol
                                ├─ submissions: random payloads, packed and committed in Go
                                └─ finalizations: the real aggregation guest (internal/aggregation)
```

- A **scenario** lists L1 calls in order: `submitBlobs`, `submitCalldata` or `finalize`.
  It gives only the shape (payload sizes, block counts, message counts, tails). The tool
  carries every value the contract checks for continuity from one step to the next.
- **Submissions** are built in Go: blob packing, KZG commitment and proof, versioned
  hash, calldata chunk hash, and the data rolling hash. Each formula is checked against
  vectors made by the spec's own code (`testdata/generate.py`).
- **Finalizations** come from the production rollup-aggregation guest, run on made-up
  rollup proofs (`internal/aggregation`, [PR#4858](https://github.com/LFDT-Lineth/lineth-monorepo/pull/4858)). Their public-input hash, roots, offsets and
  program VKs are the guest's, not a Go copy of the spec.
- `seed` in each scenario fixes every random value, so every byte except the proof is the
  same on every run.

## Run

From `prover-ray/`:

```bash
cmd/contract-fixtures/autoupdate.sh
```

It builds the aggregation guest from this checkout (needs the guest toolchain:
`make -C ../riscv-guests install-deps`) and writes the outputs. To reuse a built guest, set
`LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS` to a folder holding
`rollup-aggregation-v<version>-<program id>.elf`. Measured on an Apple M4 Pro with a built
guest: about 13 s for all scenarios.

The outputs are **not committed** (they are in `.gitignore`), so `git status` stays clean
after a run. They depend on the guest's Program ID, which differs between a macOS and a
Linux build, so each machine makes its own.

## What it writes

One folder per scenario, one file per step, numbered by step:

| File | Contents | The contract test uses it to |
|---|---|---|
| `start.json` | Finalized block, block hash, L1→L2 and forced-transaction state, data position (genesis), chain configuration and its hash, `programKeys` (every VK the guest reported, plus the aggregation VK) | initialize the contract |
| `NN-submission-blobs.json` | `parentDataRollingHash`, `storedDataRollingHash`, and per blob: `blob`, `kzgCommitment`, `kzgProof`, `versionedHash` | send a blob transaction to `submitBlobs` |
| `NN-submission-calldata.json` | `compressedData`, `parentDataRollingHash`, `storedDataRollingHash`, `chunkHash` | call `submitDataAsCalldata` |
| `NN-finalization.json` | `parent` (the last finalized block the call names), `response` (the prover's real `getZkRollupAggregationProofV1` response: proof, `programVk`, `verifierHash`, public inputs), `forcedTransactions` (to store first), `snarkPublicInputs` (the two numbers the verifier gets) | call `finalizeBlocks` |

`snarkPublicInputs` are `[public-input hash mod r, aggregation program VK mod r]`, in
decimal, with `r` the BN254 scalar field order.

The verifier implements `IPlonkVerifierRiscV`, so it declares `VERIFIER_HASH`, the key L1
registers a verifier under: `keccak256("IntegrationTestTrueVerifier")`, the value prover-ray's
dev modes report as the response's `verifierHash` and the hash e2e deploys with. The tool
copies that `verifierHash` into each finalization's `response`. It is a label, not a fingerprint of the verifying key as real
verifiers' hashes are.

## Scenarios

| Scenario | Tests |
|---|---|
| `01-one-blob-one-finalization` | the simplest round trip, with L2→L1 messages and one L1→L2 message |
| `02-several-blobs-one-transaction` | three blobs in one transaction: the finalization must end after the last one |
| `03-two-finalizations-in-a-row` | the second finalization's parent values are what the first stored |
| `04-shared-blob` | one blob shared by two finalizations: a tail is left, and the blob is not folded twice |
| `05-two-finalizations-inside-one-blob` | three finalizations in one blob; the middle one is accepted only because the tail drops |
| `06-calldata` | calldata: the chunk hash is keccak256 of the data, and no tail is ever left |
| `07-blobs-then-calldata` | blobs and calldata in one finalization |
| `08-forced-transactions` | forced transactions: stored hashes, deadlines inside the finalized blocks |
| `10-messages-across-rollups` | two rollups with 40 messages: one message tree spans the junction |

Each scenario file explains itself in `description` and in each step's `why`; the tool
prints them as it runs. Number 09 is kept for the migration scenario, which is outside
these PRs.

To add a scenario, copy one, change the steps, and run `autoupdate.sh`. The tool refuses a
scenario the contract would have to reject (`scenario.go`, the `err…` values), so a
failing contract test means a real bug, not bad test data.

## Verify

From `prover-ray/`:

```bash
# 1. Unit tests: the scenario checks, the end-position rules, every committed scenario is
#    valid, and the Go formulas against the spec vectors.
go test ./cmd/contract-fixtures/...

# 2. The spec vectors are still what the spec produces (from the repository root, with
#    rollup_spec/requirements.txt installed); no diff expected. CI runs the same.
python prover-ray/cmd/contract-fixtures/testdata/generate.py && git diff --exit-code prover-ray/cmd/contract-fixtures/testdata

# 3. Two runs give the same fixtures except the proofs (needs a staged guest).
GUEST=rollup-aggregation scripts/stage-guest.sh /tmp/guest
CONTRACT_FIXTURES_GUEST_DIR=/tmp/guest go test ./cmd/contract-fixtures -run Reproducible -v
```

4. After `autoupdate.sh`, check that the written files chain together the way the
   contract requires. This reads only the outputs, so it checks the tool's result rather
   than its code:

```bash
python3 - <<'EOF'
import hashlib, json, pathlib

R = 21888242871839275222246405745257275088548364400416034343698204186575808495617  # BN254 scalar field

for d in sorted(pathlib.Path("../contracts/test/hardhat/_testData/riscv").iterdir()):
    start = json.loads((d / "start.json").read_text())
    data, stored = start["dataRollingHash"], set()
    prev = {"endBlockNumber": start["blockNumber"], "endBlockHash": start["blockHash"],
            "endDataRollingHash": start["dataRollingHash"], "finalSharedBlobCarryOverTailBytes": 0,
            "endProcessedFtxNumber": start["processedFtxNumber"]}
    for f in sorted(d.glob("[0-9]*.json")):
        x = json.loads(f.read_text())
        if "submission" in f.name:
            assert x["parentDataRollingHash"] == data, f"{f}: submission does not chain"
            data = x["storedDataRollingHash"]
            stored.add(data)
            for b in x.get("blobs", []):
                h = hashlib.sha256(bytes.fromhex(b["kzgCommitment"][2:])).hexdigest()
                assert b["versionedHash"] == "0x01" + h[2:], f"{f}: versioned hash"
            continue
        pi, par = x["response"]["publicInputs"], x["parent"]
        assert par["blockNumber"] == prev["endBlockNumber"], f"{f}: parent block"
        assert x["response"]["startBlockNumber"] == par["blockNumber"] + 1, f"{f}: start block"
        assert pi["parentBlockHash"] == prev["endBlockHash"], f"{f}: parent block hash"
        assert pi["parentDataRollingHash"] == prev["endDataRollingHash"], f"{f}: parent data position"
        assert pi["parentSharedBlobCarryOverTailBytes"] == prev["finalSharedBlobCarryOverTailBytes"], f"{f}: parent tail"
        assert pi["endDataRollingHash"] in stored, f"{f}: ends at no submitted position"
        assert pi["parentFtxNumber"] == par["forcedTransactionNumber"] == prev["endProcessedFtxNumber"], f"{f}: ftx"
        if x["forcedTransactions"]:
            last = x["forcedTransactions"][-1]
            assert (last["number"], last["rollingHash"]) == (pi["endProcessedFtxNumber"], pi["endFtxRollingHash"]), f"{f}: ftx end"
        vk = x["response"]["programVk"]
        assert x["snarkPublicInputs"][1] == str(int(vk, 16) % R), f"{f}: second public input"
        assert set(pi["programVks"]) | {vk} <= set(start["programKeys"]), f"{f}: VK not in programKeys"
        prev = pi
    print("ok", d.name)
EOF
```

It prints `ok` per scenario. It checks that:

- each submission starts where the previous one ended;
- each blob's versioned hash is `0x01 ‖ sha256(commitment)[1:]`;
- each finalization starts at the previous one's end: block, block hash, data position,
  tail and forced-transaction number;
- each finalization ends at a submitted data position;
- the second verifier input is the program VK mod `r`;
- every VK the finalization uses is in `programKeys`.

**Not checked by these steps:**

- the first verifier input (the public-input hash) and the proofs;
- the KZG proofs;
- whether the contract accepts any of it.

The guest computes the hash and prover-ray proves it. `RiscVFixtures.ts` checks them on an
EVM: from `contracts/`, `pnpm run autoupdate`, then
`npx hardhat test test/hardhat/rollup/LinethRollup/RiscVFixtures.ts`. Before review, these were also
checked once by hand on macOS, with tools that are not in the repository:

- the spec's L1 model accepted all 14 finalizations, with equal public inputs;
- the generated verifier, run in an EVM, accepted all 14 proofs and rejected each with a
  changed input.

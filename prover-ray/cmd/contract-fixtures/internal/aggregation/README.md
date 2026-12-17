# aggregation: the real aggregation guest on made-up rollup proofs

Part of the contract-fixtures tool (issue #4830). The L1 rollup contract's tests need
finalizations, and a finalization's values (the public-input hash, the L2→L1 roots, the
messaging offsets, the bridge rolling hash, the program VKs) are what the
**rollup-aggregation guest** outputs. This package runs that guest, the production one, so
the fixtures cannot drift from it. It does not write fixtures: the tool in
`prover-ray/cmd/contract-fixtures` does.

## What happens

```
made-up rollup public inputs ──BuildRequest──► aggregation request (SSZ, schema 0x0006)
                                                │  one devmode inner proof per rollup
                                                ▼
                    Run: backend.Core.Prove in dev-zkvm mode
                    (the guest ELF runs in the zkc interpreter)
                                                │
                                                ▼
       Output: guest output, decoded public inputs, dev PLONK proof, aggregation program VK
```

- **No real block or rollup proof is needed.** The aggregation guest reads only each
  rollup's public inputs and a proof of them. In dev-zkvm, an inner proof is a *devmode
  proof*: a proof anyone can make (it proves nothing), which the guest still checks. So the
  rollup values can be chosen by the test.
- The **dev PLONK proof** around the guest's output is what L1's dev verifier checks. Its
  bytes change on every run (gnark blinds with random values); everything else is the same
  for the same request and guest.

## Files

| File | What it does |
|---|---|
| `request.go` | `BuildRequest`: rollups → the guest's SSZ input. Each rollup's output hash is `keccak256(0x0005 ‖ SSZ(public inputs))`, as the rollup guest outputs it. |
| `inner_proof.go` | `innerProof`: the devmode proof of that hash under the rollup's program VK. Refuses a VK limb that is not a KoalaBear field element. |
| `aggregation.go` | `FindGuest` (the one staged ELF and its Program ID, from the file name) and `Run` (the guest in dev-zkvm). |
| `prover-ray/utils/ssz/rollup_public_inputs.go` | `EncodeRollupPublicInputs`, the SSZ of a rollup's public inputs. Before, prover-ray only passed these bytes through. |
| `prover-ray/utils/ssz/testdata/generate.py`, `rollup_public_inputs.json` | A golden vector made by the spec's own encoder (`rollup_ssz._ssz_rollup_public_input`). |

## Run and verify

From `prover-ray/`:

```bash
# 1. Without the guest: SSZ encoder against the spec vector, FindGuest, a bad VK refused.
go test ./utils/ssz ./cmd/contract-fixtures/...

# 2. With the real guest (needs the guest toolchain: make -C ../riscv-guests install-deps).
make -C ../riscv-guests/rollup_aggregation compile
REAL_GUEST_TESTS=1 go test ./cmd/contract-fixtures/internal/aggregation -v

# 3. The SSZ golden vector is still what the spec produces (from the repository root, with
#    rollup_spec/requirements.txt installed); no diff expected. CI runs the same.
python prover-ray/utils/ssz/testdata/generate.py && git diff --exit-code prover-ray/utils/ssz/testdata
```

What each step shows:

| Test | Shows |
|---|---|
| `TestEncodeRollupPublicInputsMatchesSpec` | The Go encoder writes the same bytes as the spec's, for a vector using every field and list kind. |
| `TestFindGuest` | Exactly one staged guest is accepted: with two, the tool would have to guess which one to use, and could silently build the fixtures from a stale one. |
| `TestBuildRequestRejectsNonCanonicalVK` | A VK that cannot be proven under is refused, not silently reduced. |
| `TestRunSample` (real guest) | `Run` returns the guest's own committed sample output byte for byte, plus a 768-byte PLONK proof. |
| `TestRunMadeUpRequest` (real guest) | The core idea: a request built in Go from made-up values is accepted by the real guest, and its output carries those values. It also shows the guest lists every program VK it saw, which L1 must allow. |

Measured on an Apple M4 Pro: each real-guest test takes about 1 s.

## Where the guest comes from

`FindGuest` expects one `rollup-aggregation-v<version>-<program id>.elf` in a folder. Stage it
with the existing script, which builds it from this checkout or takes it from a folder of
built artifacts:

```bash
GUEST=rollup-aggregation prover-ray/scripts/stage-guest.sh <dir> [artifacts dir]
```

The Program ID is keccak256 of the ELF. It depends on the host `clang` that compiles the
guest's Constantine library, so a macOS and a Linux build of the same commit give different
IDs (measured 2026-12-17). The fixtures are regenerated on each machine, so this does not
break them.

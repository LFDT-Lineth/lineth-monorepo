# SSZ vectors

`EncodeStatelessInput` targets the zesu decoder
(`src/stateless/stateless/ssz.zig`) at the commit pinned by
`riscv-guests/l2_execution/build.zig.zon`:

- Inner schema: the fork index of the request's `forkName` (Osaka `0x12`, Amsterdam `0x15`), then
  revision `1`. The golden vectors are Amsterdam inputs (`0x1501`).
- A 16-byte fixed section: payload offset, witness offset, inline uint64 chain ID.
  There is no public-keys field.
- Witness items are bounded per item: 1 KiB per state node and header, 64 KiB
  per code.
- Five empty execution-request lists: deposits, withdrawals, consolidations,
  builder deposits and builder exits.
- The outer L2 execution envelope uses `0x0002`.

`generate.py` defines the wire containers and uses `rollup_spec` field converters
with remerkleable for serialization. It supports empty execution requests only.

From the repository root, in an environment with `rollup_spec/requirements.txt`
installed (Python 3.11 or 3.12):

```bash
python prover-ray/utils/ssz/testdata/generate.py
cd prover-ray && go test ./utils/ssz ./backend ./backend/jobadapter
```

The generator also updates
`backend/jobadapter/testdata/single_block_expected.ssz`, which duplicates payload0,
and writes `l2_execution_output.ssz`: the `guestOutput` of the spec's reference
response
`rollup_spec/src/rollup_spec/prover_io/testdata/10-11-getZkL2ExecutionProofV1.response.json`
as raw bytes, for `riscv-guests/guest_common/test/l2_execution_proof_test.zig`.

It also writes the rollup guest input (`0x0004 || SSZ(rollup private input)`) for
the spec's reference request
`rollup_spec/src/rollup_spec/prover_io/testdata/10-14-getZkRollupProofV1.request.json`
(`rollup_input`), and for the same request with no boundary hash and a calldata
chunk in place of the blob (`rollup_input_calldata`). `backend/jobadapter` builds
the input from each request and checks it against these bytes.

It also writes the rollup-aggregation guest input
(`0x0006 || SSZ(rollup-aggregation private input)`) for the spec's reference
request
`rollup_spec/src/rollup_spec/prover_io/testdata/10-18-getZkRollupAggregationProofV1.request.json`
(`aggregation_input`). `backend/jobadapter` builds the input from the request and
checks it against these bytes.

It also writes the rollup-aggregation guest output
(`publicInputHash || frame`, `frame = 0x0007 || SSZ(finalization public inputs)`, `publicInputHash` the hash the L1 contract computes in `_computePublicInput` before its reduction modulo the field)
for the public inputs of the spec's reference response
`rollup_spec/src/rollup_spec/prover_io/testdata/10-18-getZkRollupAggregationProofV1.response.json`
(`aggregation_output`), and for the same public inputs with messaging-block
offsets (`aggregation_output_offsets`). `backend` decodes them and checks them
against that response. `riscv-guests/rollup_aggregation` decodes them and
re-encodes them to the same bytes.

| Fixture | Bytes | SHA-256 |
| --- | ---: | --- |
| payload0 | 772 | `1c5f4c6d7824e006abfbc13bb5b766b78a7fc61efe2d1bb3e65912b274d2fe3e` |
| payload1 | 772 | `88d3c88127dd4460668fc9c83a3098b97649aa6888326d55666e8ca392600642` |
| full | 1099 | `ad56803912126e7d60ed5eee3f89b742ec6908c5fc3f0daef93e50db51cceaaa` |
| l2_execution_output | 370 | `d16135f2d4662a0cd7cf30a492aff3718602a549948684cb47e3e2eeb361b293` |
| rollup_input | 132197 | `bc47b47474e44b7825d969da5010b89d49920ff1592ec070ee4511421d7e3cdc` |
| rollup_input_calldata | 999 | `2459d8aeb97ea9bec83f2a807f4d4b99ca5364985128dd57bf2de608b9c00a88` |
| aggregation_input | 1028 | `d0de18ebf6ec2d1848d4bd7b62be854e98c0476ee56abed14c185194c32ddac6` |
| aggregation_output | 486 | `62caf1ff34a50de7b444ae7c63a29de19e174ab72a9f630d0b513f1b796cf10f` |
| aggregation_output_offsets | 490 | `b64bb05565621b7e98050825bbbfd72ca9e357304058e186a493925fff3e355a` |

`payload0` and `payload1` cover single-block coordinator fixture inputs.
`full` additionally covers withdrawals, versioned hashes, extra data, block access
lists, a nonzero slot number, a multibyte base fee, both legacy and EIP-1559
transactions, and multiple witness entries. These synthetic fixtures test
serialization, not valid block execution.

## Executable guest fixture

`backend/jobadapter/testdata/request_guest_fixture.json` is the JSON form of
`riscv-guests/l2_execution/test/testdata/stateless_input.ssz` (Osaka), and
`request_guest_fixture_amsterdam.json` that of `stateless_input_amsterdam.ssz`,
including their real witness data.
`TestDecodeL2ExecutionRequest_Regression_GuestFixture` checks that the entire
JSON-to-SSZ path reproduces the guest fixture byte for byte, independently of the
Python-generated golden vectors.

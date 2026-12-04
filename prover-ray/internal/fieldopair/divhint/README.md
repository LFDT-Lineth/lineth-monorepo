# A cheaper DIV hint for the field accelerator

The field accelerator of arithmetization PR #4495 (`lib/field/field.zkc`, embedded in this package) proves each call with one constrained `mulmod_384`. Its result comes from an unconstrained native hint, `hint_field_op_384`, which computes:

- MUL as a · b;
- DIV as a · b^(p−2) (Fermat);
- SQRT as a^((p+1)/4).

Every call costs the same rows. It's the trace time that differs: a DIV or SQRT runs an exponentiation of about 380 squarings and products of u768 values mod p, where a MUL runs one product.

prover-ray traces each shard with the zkc interpreter. The interpreter runs a `#[native]` body after lowering it (16-bit registers, divisions lowered), so the u768 `%` in that loop is expensive.

This folder holds a DIV hint by the binary extended Euclidean algorithm (`hint_div_eea` in `eea.zkc`). It inverts b with shifts and subtractions, then takes one product. A DIV costs about a tenth of the trace time, with the same results.

## Measurements

These are `zkc trace` times (zkc v1.2.38, Apple M2 Pro) of 300 chained calls, less the time with 0 calls:

| Operation | `hint_field_op_384` (#4495) | `hint_div_eea` | Faster by |
|---|---|---|---|
| DIV, secp256k1 Fp | 86 ms per call | 8.3 ms per call | 10.4× |
| DIV, BLS12-381 Fp | 105 ms per call | 11.3 ms per call | 9.3× |
| SQRT, secp256k1 Fp | 86 ms per call | (not changed) | |
| SQRT, BLS12-381 Fp | 106 ms per call | (not changed) | |
| MUL, either field | about 0 | (not changed) | |

- **Same results:** both hints give the same result over 64 chained DIVs in secp256k1 Fp and Fr, BN254 Fp and BLS12-381 Fp. A division by zero gives 0 in both.
- **Execute is much cheaper than trace:** the same Fermat DIV took about 5.4 ms per call with `zkc execute` on the interpreter, and about 0.18 ms with gogen. prover-ray runs execute and the fast pass with gogen, so only the per-shard trace pays this cost.

## Does it matter?

**Not much with the formulas used now.** With the projective formulas of the Constantine fork's master (`47267e2`), an ecrecover makes 3 DIV and 1 SQRT calls against about 1,870 MULs. On the 2M block that's 106 DIVs and 35 SQRTs: about 12 s of its 11m55s of shard tracing. The EEA hint would save about 8 s of that. See [the end-to-end report](../e2e-report.md).

**It decides whether affine formulas can pay off.** The fork's unmerged `perf/affine-for-accelerated` branch replaces Jacobian steps with affine ones, at one DIV each: about 300 DIVs per ecrecover.
- With the Fermat hint, that adds about 26 s of trace per ecrecover, while the accelerator itself saves about 11 s per ecrecover. That's why the end-to-end comparison keeps the branch out.
- With the EEA hint, it would add about 2.5 s per ecrecover. Re-evaluate the branch against the rows it saves before adopting it.

SQRT keeps the exponentiation. There is one per ecrecover, so it costs little.

## Applying it to #4495

Replace the DIV branch of `hint_field_op_384` with the body of `hint_div_eea`, inlined. zkc doesn't allow calling a function inside a `#[native]` body. Keep the outputs as they are: `res`, with `non_square = 0`, and 0 for a division by zero.

The hint is unconstrained, so this changes completeness only, not soundness: the AIR still checks `a == res · b`. The loop runs a data-dependent number of times (at most about 2·log2 p), which is fine for a hint.

zkc constraints met while writing it:
- A nested ternary needs braces, so split it into variables.
- A modular subtraction in u384 overflows; take the sum in u385, then split it.
- `-g` goes before the command (`zkc -g execute`).

## Reproducing

The input is `{ "data": "0x<op>_<field>_<calls>" }`: three u16 words.
- op: 0 MUL, 1 DIV, 2 SQRT.
- field: 1 secp256k1 Fp, 2 secp256k1 Fr, 5 BN254 Fp, 6 BN254 Fr, 7 BLS12-381 Fr, 8 BLS12-381 Fp.
- calls: the number of chained calls.

```sh
echo '{ "data": "0x0001_0008_012c" }' > in.json      # 300 DIVs in BLS12-381 Fp
time zkc trace in.json fermat.zkc > /dev/null          # the hint of #4495
time zkc trace in.json eea.zkc > /dev/null             # the extended Euclidean DIV hint
zkc execute in.json fermat.zkc; zkc execute in.json eea.zkc   # the same result
```

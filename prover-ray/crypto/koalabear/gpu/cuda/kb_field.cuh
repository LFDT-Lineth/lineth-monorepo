// KoalaBear field and degree-6 extension arithmetic on the device, in
// gnark-crypto's representation: Montgomery form (R = 2^32), fully reduced,
// E6 = E2[v]/(v^3 - (1+u)), E2 = Fp[u]/(u^2 - 3), limbs in the order
// (B0.A0, B0.A1, B1.A0, B1.A1, B2.A0, B2.A1). Field values are unique, so
// any correct formula gives gnark's bits.
#pragma once
#include <cstdint>

#define KB_P 2130706433u        // 2^31 - 2^24 + 1
#define KB_QINVNEG 2130706431u  // -p^-1 mod 2^32

// ---------------------------------------------------------------- field ---

// Reductions use an unsigned min: when r < p, r - p wraps above r. Inputs
// are < p < 2^31, so no sum overflows 32 bits.
__device__ __forceinline__ uint32_t kb_add(uint32_t a, uint32_t b) {
    uint32_t r = a + b;
    return min(r, r - KB_P);
}

__device__ __forceinline__ uint32_t kb_sub(uint32_t a, uint32_t b) {
    uint32_t r = a - b;
    return min(r, r + KB_P);
}

// Montgomery product: a*b*2^-32 mod p, fully reduced as gnark's Mul.
__device__ __forceinline__ uint32_t kb_mul(uint32_t a, uint32_t b) {
    uint64_t t = (uint64_t)a * b;
    uint32_t m = (uint32_t)t * KB_QINVNEG;
    uint32_t r = (uint32_t)((t + (uint64_t)m * KB_P) >> 32);
    return min(r, r - KB_P);
}


// x^(p-2): the inverse of x, and 0 for 0 (as gnark's inverses).
__device__ __forceinline__ uint32_t kb_inv(uint32_t x) {
    // p - 2 = 0x7effffff
    uint32_t r = x;          // bit 30 (top)
    uint32_t e = 0x7effffffu;
    for (int b = 29; b >= 0; b--) {
        r = kb_mul(r, r);
        if ((e >> b) & 1) r = kb_mul(r, x);
    }
    return r;
}

struct E2 { uint32_t a0, a1; };
struct E6 { E2 b0, b1, b2; };

__device__ __forceinline__ E2 e2_add(E2 x, E2 y) { return {kb_add(x.a0, y.a0), kb_add(x.a1, y.a1)}; }
__device__ __forceinline__ E2 e2_sub(E2 x, E2 y) { return {kb_sub(x.a0, y.a0), kb_sub(x.a1, y.a1)}; }
__device__ __forceinline__ E2 e2_neg(E2 x) { return {kb_sub(0, x.a0), kb_sub(0, x.a1)}; }
__device__ __forceinline__ uint32_t kb_mul3(uint32_t x) { return kb_add(kb_add(x, x), x); }

// (x0 + x1 u)(y0 + y1 u) = x0 y0 + 3 x1 y1 + (x0 y1 + x1 y0) u
__device__ __forceinline__ E2 e2_mul(E2 x, E2 y) {
    uint32_t d = kb_mul(x.a0, y.a0), c = kb_mul(x.a1, y.a1);
    uint32_t a = kb_mul(kb_add(x.a0, x.a1), kb_add(y.a0, y.a1));
    return {kb_add(d, kb_mul3(c)), kb_sub(a, kb_add(d, c))};
}
__device__ __forceinline__ E2 e2_scale(E2 x, uint32_t s) { return {kb_mul(x.a0, s), kb_mul(x.a1, s)}; }
// times the cubic non-residue 1 + u: (x0 + 3 x1) + (x0 + x1) u
__device__ __forceinline__ E2 e2_mul_xi(E2 x) { return {kb_add(x.a0, kb_mul3(x.a1)), kb_add(x.a0, x.a1)}; }
__device__ __forceinline__ E2 e2_inv(E2 x) {
    uint32_t t = kb_inv(kb_sub(kb_mul(x.a0, x.a0), kb_mul3(kb_mul(x.a1, x.a1))));
    return {kb_mul(x.a0, t), kb_sub(0, kb_mul(x.a1, t))};
}

__device__ __forceinline__ E6 e6_lift(uint32_t b) { return {{b, 0}, {0, 0}, {0, 0}}; }
__device__ __forceinline__ E6 e6_add(E6 x, E6 y) { return {e2_add(x.b0, y.b0), e2_add(x.b1, y.b1), e2_add(x.b2, y.b2)}; }
__device__ __forceinline__ E6 e6_sub(E6 x, E6 y) { return {e2_sub(x.b0, y.b0), e2_sub(x.b1, y.b1), e2_sub(x.b2, y.b2)}; }
__device__ __forceinline__ E6 e6_neg(E6 x) { return {e2_neg(x.b0), e2_neg(x.b1), e2_neg(x.b2)}; }
__device__ __forceinline__ E6 e6_scale(E6 x, uint32_t s) { return {e2_scale(x.b0, s), e2_scale(x.b1, s), e2_scale(x.b2, s)}; }
// (a0 + a1 v + a2 v^2)(b0 + b1 v + b2 v^2), v^3 = xi
__device__ __forceinline__ E6 e6_mul(E6 a, E6 b) {
    E2 c0 = e2_add(e2_mul(a.b0, b.b0), e2_mul_xi(e2_add(e2_mul(a.b1, b.b2), e2_mul(a.b2, b.b1))));
    E2 c1 = e2_add(e2_add(e2_mul(a.b0, b.b1), e2_mul(a.b1, b.b0)), e2_mul_xi(e2_mul(a.b2, b.b2)));
    E2 c2 = e2_add(e2_add(e2_mul(a.b0, b.b2), e2_mul(a.b1, b.b1)), e2_mul(a.b2, b.b0));
    return {c0, c1, c2};
}
// gnark-crypto's E6.Inverse (Algorithm 17 of eprint 2010/354); 0 maps to 0.
__device__ __forceinline__ E6 e6_inv(E6 x) {
    E2 t0 = e2_mul(x.b0, x.b0), t1 = e2_mul(x.b1, x.b1), t2 = e2_mul(x.b2, x.b2);
    E2 t3 = e2_mul(x.b0, x.b1), t4 = e2_mul(x.b0, x.b2), t5 = e2_mul(x.b1, x.b2);
    E2 c0 = e2_sub(t0, e2_mul_xi(t5));
    E2 c1 = e2_sub(e2_mul_xi(t2), t3);
    E2 c2 = e2_sub(t1, t4);
    E2 t6 = e2_add(e2_mul(x.b0, c0), e2_mul_xi(e2_add(e2_mul(x.b2, c1), e2_mul(x.b1, c2))));
    t6 = e2_inv(t6);
    return {e2_mul(c0, t6), e2_mul(c1, t6), e2_mul(c2, t6)};
}
__device__ __forceinline__ bool e6_is_zero(E6 x) {
    return (x.b0.a0 | x.b0.a1 | x.b1.a0 | x.b1.a1 | x.b2.a0 | x.b2.a1) == 0;
}

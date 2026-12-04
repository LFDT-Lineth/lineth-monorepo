// Kernels of the PCS opening: row gathers from device-resident codewords
// and the DEEP combination of fri's Level.EvalsAt. Same field conventions as
// kb.cu (see kb_field.cuh); extension vectors are six planes.

#include <cstdint>
#include <cuda_runtime.h>

#include "kb_field.cuh"
#include "kbd.h"

extern cudaStream_t kb_stream(int s);
extern int kb_fail(cudaError_t e, const char* what);
#define CKL(what) do { if (kb_fail(cudaGetLastError(), what)) return 1; } while (0)

static unsigned blocks_for(uint64_t n, unsigned t) { return (unsigned)((n + t - 1) / t); }

__device__ __forceinline__ E6 ld6(const uint32_t* p, uint64_t stride, uint64_t i) {
    return {{p[i], p[stride + i]}, {p[2 * stride + i], p[3 * stride + i]}, {p[4 * stride + i], p[5 * stride + i]}};
}
__device__ __forceinline__ void st6(uint32_t* p, uint64_t stride, uint64_t i, E6 v) {
    p[i] = v.b0.a0; p[stride + i] = v.b0.a1;
    p[2 * stride + i] = v.b1.a0; p[3 * stride + i] = v.b1.a1;
    p[4 * stride + i] = v.b2.a0; p[5 * stride + i] = v.b2.a1;
}
__device__ __forceinline__ E6 ldw6(const uint32_t* w) { return {{w[0], w[1]}, {w[2], w[3]}, {w[4], w[5]}}; }

// out[j*ncols + c] = code[c*colStride + rows[j]].
__global__ void k_gather_rows(const uint32_t* code, uint64_t colStride, int ncols, const uint32_t* rows, int nrows,
                              uint32_t* out) {
    uint64_t t = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (t >= (uint64_t)nrows * ncols) return;
    uint64_t j = t / ncols, c = t % ncols;
    out[t] = code[c * colStride + rows[j]];
}

// dbi[e] = 1 / (gen^e - zeta), e < n, six planes n apart: the denominators of
// a DEEP level (fri's Level.DenomBaseInv), each thread raising gen to its own
// exponent. zeta never lands on the domain (checked on the host), so no
// denominator is zero.
__global__ void k_denom_inv(uint32_t* dbi, uint32_t n, uint32_t gen, uint32_t one, KbE6 zeta) {
    uint32_t e = blockIdx.x * blockDim.x + threadIdx.x;
    if (e >= n) return;
    uint32_t x = one, b = gen;
    for (uint32_t k = e; k; k >>= 1) {
        if (k & 1) x = kb_mul(x, b);
        b = kb_mul(b, b);
    }
    st6(dbi, n, e, e6_inv(e6_sub(e6_lift(x), ldw6(zeta.w))));
}

// g[pos] = sum_c alpha_c * col_c[pos], six planes n apart.
__global__ void k_deep_combine(const KbDeepCol* cols, int ncols, uint32_t n, uint32_t* g) {
    uint32_t pos = blockIdx.x * blockDim.x + threadIdx.x;
    if (pos >= n) return;
    E6 acc = e6_lift(0);
    for (int c = 0; c < ncols; c++) {
        const KbDeepCol& d = cols[c];
        E6 a = ldw6(d.alpha);
        if (d.isExt) {
            acc = e6_add(acc, e6_mul(a, ld6(d.ptr, d.planeStride, pos)));
        } else {
            acc = e6_add(acc, e6_scale(a, d.ptr[pos]));
        }
    }
    st6(g, n, pos, acc);
}

// evals[pos] (+)= sum_z (g[pos] - claim_z) * scale_z * dbi[(bitrev(pos) - rot_z) mod n]; with init, the sum
// starts from alphaTop * running[pos] (zero without running).
__global__ void k_deep_points(const uint32_t* g, uint32_t n, int logn, const KbDeepPoint* pts, int npts,
                              const uint32_t* dbi, uint32_t* evals, const uint32_t* running, const uint32_t* alphaTop,
                              int init) {
    uint32_t pos = blockIdx.x * blockDim.x + threadIdx.x;
    if (pos >= n) return;
    E6 acc;
    if (!init) {
        acc = ld6(evals, n, pos);
    } else if (running) {
        acc = e6_mul(ldw6(alphaTop), ld6(running, n, pos));
    } else {
        acc = e6_lift(0);
    }
    uint32_t e = logn == 0 ? 0 : (__brev(pos) >> (32 - logn));
    uint32_t mask = n - 1;
    E6 gv = ld6(g, n, pos);
    for (int k = 0; k < npts; k++) {
        const KbDeepPoint& p = pts[k];
        E6 t = e6_scale(e6_sub(gv, ldw6(p.claim)), p.scale);
        acc = e6_add(acc, e6_mul(t, ld6(dbi, n, (e - p.rot) & mask)));
    }
    st6(evals, n, pos, acc);
}

// w[j] = om / (z - om), om = omega^j, six planes n apart; one is 1 in
// Montgomery form.
__global__ void k_lagrange_weights(uint32_t* w, uint32_t n, uint32_t omega, uint32_t one, const uint32_t* zp) {
    uint32_t j = blockIdx.x * blockDim.x + threadIdx.x;
    if (j >= n) return;
    uint32_t om = one, x = omega;
    for (uint32_t e = j; e; e >>= 1) {
        if (e & 1) om = kb_mul(om, x);
        x = kb_mul(x, x);
    }
    E6 d = ldw6(zp);
    d.b0.a0 = kb_sub(d.b0.a0, om);
    st6(w, n, j, e6_scale(e6_inv(d), om));
}

// partials[(c*bpc + b)*6 + l]: limb l of block b's share of sum_j w[j]*col_c[j].
#define INNER_T 256
__global__ void k_inner_products(const KbEvalCol* cols, const uint32_t* w, uint32_t n, uint32_t* partials, int bpc) {
    __shared__ uint32_t sh[6][INNER_T];
    const KbEvalCol& c = cols[blockIdx.y];
    E6 acc = e6_lift(0);
    for (uint32_t j = blockIdx.x * INNER_T + threadIdx.x; j < n; j += (uint32_t)bpc * INNER_T) {
        E6 wj = ld6(w, n, j);
        if (c.isExt) {
            acc = e6_add(acc, e6_mul(wj, ldw6(c.ptr + 6 * (uint64_t)j)));
        } else {
            acc = e6_add(acc, e6_scale(wj, c.ptr[j]));
        }
    }
    uint32_t v[6] = {acc.b0.a0, acc.b0.a1, acc.b1.a0, acc.b1.a1, acc.b2.a0, acc.b2.a1};
#pragma unroll
    for (int l = 0; l < 6; l++) sh[l][threadIdx.x] = v[l];
    __syncthreads();
    for (int o = INNER_T / 2; o > 0; o >>= 1) {
        if (threadIdx.x < o) {
#pragma unroll
            for (int l = 0; l < 6; l++) sh[l][threadIdx.x] = kb_add(sh[l][threadIdx.x], sh[l][threadIdx.x + o]);
        }
        __syncthreads();
    }
    if (threadIdx.x < 6) partials[((uint64_t)blockIdx.y * bpc + blockIdx.x) * 6 + threadIdx.x] = sh[threadIdx.x][0];
}

// One FRI fold of a bit-reversed layer (AoS gnark E6 values):
// next[j] = (a + b)/2 + alpha (a - b) x^-1 / 2, a = layer[2j], b = layer[2j+1],
// x^-1 = genInv^bitrev(j) over the half domain.
__global__ void k_fold(const uint32_t* layer, uint32_t* next, uint32_t half, int logHalf, uint32_t genInv,
                       uint32_t inv2, uint32_t one, const uint32_t* alphap) {
    uint32_t j = blockIdx.x * blockDim.x + threadIdx.x;
    if (j >= half) return;
    uint32_t e = logHalf == 0 ? 0 : (__brev(j) >> (32 - logHalf));
    uint32_t xi = one, x = genInv;
    for (; e; e >>= 1) {
        if (e & 1) xi = kb_mul(xi, x);
        x = kb_mul(x, x);
    }
    uint32_t tw = kb_mul(xi, inv2);
    E6 a = ldw6(layer + 12 * (uint64_t)j), b = ldw6(layer + 12 * (uint64_t)j + 6);
    E6 r = e6_add(e6_scale(e6_add(a, b), inv2), e6_scale(e6_mul(ldw6(alphap), e6_sub(a, b)), tw));
    uint32_t* o = next + 6 * (uint64_t)j;
    o[0] = r.b0.a0; o[1] = r.b0.a1; o[2] = r.b1.a0; o[3] = r.b1.a1; o[4] = r.b2.a0; o[5] = r.b2.a1;
}

// Leaves of a layer tree: the six limbs of each value, then two zeros.
__global__ void k_ext_leaves(const uint32_t* layer, uint32_t* leaves, uint32_t n) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) return;
#pragma unroll
    for (int l = 0; l < 6; l++) leaves[8 * (uint64_t)i + l] = layer[6 * (uint64_t)i + l];
    leaves[8 * (uint64_t)i + 6] = 0;
    leaves[8 * (uint64_t)i + 7] = 0;
}

// Inclusive prefix products of an extension column of n values (six planes,
// plane apart), as kb_prefix_sum: block scans, the block totals scanned
// recursively, then multiplied back. Field multiplication is exact and
// commutative, so the result equals the sequential running product.
#define PPROD_B 256
__global__ void k_pprod_blocks(uint32_t* x, uint64_t plane, uint32_t n, uint32_t* tot, uint32_t nblk, uint32_t one) {
    __shared__ E6 sh[PPROD_B];
    int t = threadIdx.x;
    uint32_t i = blockIdx.x * PPROD_B + t;
    E6 v = i < n ? ld6(x, plane, i) : E6{{one, 0}, {0, 0}, {0, 0}};
    sh[t] = v;
    __syncthreads();
    for (int o = 1; o < PPROD_B; o <<= 1) {
        E6 w = t >= o ? sh[t - o] : E6{{one, 0}, {0, 0}, {0, 0}};
        __syncthreads();
        if (t >= o) sh[t] = e6_mul(sh[t], w);
        __syncthreads();
    }
    if (i < n) st6(x, plane, i, sh[t]);
    if (t == PPROD_B - 1) st6(tot, nblk, blockIdx.x, sh[t]);
}
__global__ void k_pprod_mul(uint32_t* x, uint64_t plane, uint32_t n, const uint32_t* tot, uint32_t nblk) {
    uint32_t i = blockIdx.x * PPROD_B + threadIdx.x;
    if (blockIdx.x == 0 || i >= n) return;
    st6(x, plane, i, e6_mul(ld6(x, plane, i), ld6(tot, nblk, blockIdx.x - 1)));
}

extern "C" {

int kb_fold(const uint32_t* layer, uint32_t* next, uint32_t half, int logHalf, uint32_t genInv, uint32_t inv2,
            uint32_t one, const uint32_t* alpha, int s) {
    k_fold<<<blocks_for(half, 256), 256, 0, kb_stream(s)>>>(layer, next, half, logHalf, genInv, inv2, one, alpha);
    CKL("k_fold");
    return 0;
}

int kb_ext_leaves(const uint32_t* layer, uint32_t* leaves, uint32_t n, int s) {
    k_ext_leaves<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(layer, leaves, n);
    CKL("k_ext_leaves");
    return 0;
}


int kb_lagrange_weights(uint32_t* w, uint32_t n, uint32_t omega, uint32_t one, const uint32_t* z, int s) {
    k_lagrange_weights<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(w, n, omega, one, z);
    CKL("k_lagrange_weights");
    return 0;
}

int kb_inner_products(const KbEvalCol* cols, int ncols, const uint32_t* w, uint32_t n, uint32_t* partials, int bpc,
                      int s) {
    if (ncols == 0) return 0;
    k_inner_products<<<dim3(bpc, ncols), INNER_T, 0, kb_stream(s)>>>(cols, w, n, partials, bpc);
    CKL("k_inner_products");
    return 0;
}


int kb_gather_rows(const uint32_t* code, uint64_t colStride, int ncols, const uint32_t* rows, int nrows, uint32_t* out,
                   int s) {
    uint64_t total = (uint64_t)nrows * ncols;
    if (total == 0) return 0;
    k_gather_rows<<<blocks_for(total, 256), 256, 0, kb_stream(s)>>>(code, colStride, ncols, rows, nrows, out);
    CKL("k_gather_rows");
    return 0;
}

int kb_deep_combine(const KbDeepCol* cols, int ncols, uint32_t n, uint32_t* g, int s) {
    k_deep_combine<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(cols, ncols, n, g);
    CKL("k_deep_combine");
    return 0;
}

int kb_denom_inv(uint32_t* dbi, uint32_t n, uint32_t gen, uint32_t one, KbE6 zeta, int s) {
    k_denom_inv<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(dbi, n, gen, one, zeta);
    CKL("k_denom_inv");
    return 0;
}

int kb_deep_points(const uint32_t* g, uint32_t n, int logn, const KbDeepPoint* pts, int npts, const uint32_t* dbi,
                   uint32_t* evals, const uint32_t* running, const uint32_t* alphaTop, int init, int s) {
    k_deep_points<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(g, n, logn, pts, npts, dbi, evals, running, alphaTop,
                                                                 init);
    CKL("k_deep_points");
    return 0;
}

// tot holds 6·ceil(n/B) words per level of the recursion.
int kb_prefix_product(uint32_t* x, uint64_t plane, uint32_t n, uint32_t* tot, uint32_t one, int s) {
    if (n == 0) return 0;
    uint32_t nblk = (n + PPROD_B - 1) / PPROD_B;
    k_pprod_blocks<<<nblk, PPROD_B, 0, kb_stream(s)>>>(x, plane, n, tot, nblk, one);
    CKL("k_pprod_blocks");
    if (nblk > 1) {
        if (kb_prefix_product(tot, nblk, nblk, tot + 6 * (uint64_t)nblk, one, s)) return 1;
        k_pprod_mul<<<nblk, PPROD_B, 0, kb_stream(s)>>>(x, plane, n, tot, nblk);
        CKL("k_pprod_mul");
    }
    return 0;
}

}  // extern "C"

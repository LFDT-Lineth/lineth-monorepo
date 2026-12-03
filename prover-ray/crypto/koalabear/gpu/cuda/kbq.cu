// Kernels of the global quotient (wiop/compilers/global): coset scaling,
// extension layouts, closed-form selector and cancellation tables, the
// constraint-program interpreter and the cross-coset share combination. Same
// field conventions as kb.cu (see kb_field.cuh).

#include <cstdint>
#include <cstdio>
#include <cuda_runtime.h>

#include "kb_field.cuh"
#include "kbq.h"

extern cudaStream_t kb_stream(int s);
extern int kb_fail(cudaError_t e, const char* what);
#define CKL(what) do { if (kb_fail(cudaGetLastError(), what)) return 1; } while (0)

static unsigned blocks_for(uint64_t n, unsigned t) { return (unsigned)((n + t - 1) / t); }

// dst[c*stride + i] = src[c*stride + i] * table[i], i < n, c < ncols.
__global__ void k_mul_table(uint32_t* dst, const uint32_t* src, uint64_t stride, uint32_t n, const uint32_t* table) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) return;
    uint64_t o = (uint64_t)blockIdx.y * stride + i;
    dst[o] = kb_mul(src[o], table[i]);
}

// AoS gnark E6 [n][6] <-> six planes, planeStride apart.
__global__ void k_aos_to_planar(const uint32_t* src, uint32_t* dst, uint64_t planeStride, uint32_t n) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) return;
#pragma unroll
    for (int l = 0; l < 6; l++) dst[l * planeStride + i] = src[(uint64_t)i * 6 + l];
}
__global__ void k_planar_to_aos(const uint32_t* src, uint64_t planeStride, uint32_t* dst, uint32_t n) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) return;
#pragma unroll
    for (int l = 0; l < 6; l++) dst[(uint64_t)i * 6 + l] = src[l * planeStride + i];
}

// Lagrange selector on the R cosets: out[k n + i] = num[k] / (s_k w^i - w^p),
// with pw[i] = w^i (the quotient's root of unity of order n).
__global__ void k_selector(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw,
                           const uint32_t* num, uint32_t omegaP) {
    uint64_t t = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (t >= (uint64_t)n * R) return;
    uint32_t k = t / n, i = t % n;
    uint32_t x = kb_mul(shifts[k], pw[i]);
    out[t] = kb_mul(num[k], kb_inv(kb_sub(x, omegaP)));
}

// Cancellation polynomial on the R cosets: out[k n + i] = prod_j (x - roots[j]).
__global__ void k_cancellation(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw,
                               const uint32_t* roots, int nroots) {
    uint64_t t = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (t >= (uint64_t)n * R) return;
    uint32_t k = t / n, i = t % n;
    uint32_t x = kb_mul(shifts[k], pw[i]);
    uint32_t prod = roots[nroots];  // one (Montgomery form), appended by the host
    for (int j = 0; j < nroots; j++) prod = kb_mul(prod, kb_sub(x, roots[j]));
    out[t] = prod;
}

// share m, limb l, row r: sum_k coefs[m*ratio + k] * agg[l][k n + r].
__global__ void k_combine_shares(const uint32_t* agg, uint64_t aggPlane, uint32_t* shares, uint64_t sharePlane,
                                 uint64_t shareStride, uint32_t n, int ratio, const uint32_t* coefs) {
    uint32_t r = blockIdx.x * blockDim.x + threadIdx.x;
    if (r >= n) return;
    int m = blockIdx.y, l = blockIdx.z;
    uint32_t acc = 0;
    for (int k = 0; k < ratio; k++)
        acc = kb_add(acc, kb_mul(coefs[m * ratio + k], agg[l * aggPlane + (uint64_t)k * n + r]));
    shares[m * shareStride + l * sharePlane + r] = acc;
}

__global__ void k_add(uint32_t* dst, const uint32_t* src, uint64_t count) {
    uint64_t i = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (i < count) dst[i] = kb_add(dst[i], src[i]);
}

// ------------------------------------------------------------ interpreter ---

// Operands: kind in the top 4 bits, index below.
enum { OP_BREG = 0, OP_EREG = 1, OP_BLEAF = 2, OP_ELEAF = 3, OP_BCONST = 4, OP_ECONST = 5 };

struct Ctx {
    const uint32_t* consts;  // 6 words per constant
    const KbLeaf* leaves;
    uint32_t k, i, n;
    uint64_t stride;
};

__device__ __forceinline__ uint64_t leaf_pos(const KbLeaf& lf, const Ctx& c) {
    uint32_t j = c.i + lf.offset;
    if (j >= c.n) j -= c.n;
    return (uint64_t)c.k * c.stride + j;
}

template <int NB, int NE>
struct Regs {
    uint32_t b[NB > 0 ? NB : 1];
    E6 e[NE > 0 ? NE : 1];
};

template <int NB, int NE>
__device__ __forceinline__ uint32_t get_base(uint32_t opnd, const Regs<NB, NE>& R, const Ctx& c) {
    uint32_t kind = opnd >> 28, idx = opnd & 0x0fffffff;
    switch (kind) {
    case OP_BREG: return R.b[idx];
    case OP_BLEAF: { const KbLeaf& lf = c.leaves[idx]; return lf.ptr[leaf_pos(lf, c)]; }
    default: return c.consts[6 * idx];  // OP_BCONST
    }
}

template <int NB, int NE>
__device__ __forceinline__ E6 get_ext(uint32_t opnd, const Regs<NB, NE>& R, const Ctx& c) {
    uint32_t kind = opnd >> 28, idx = opnd & 0x0fffffff;
    switch (kind) {
    case OP_EREG: return R.e[idx];
    case OP_ELEAF: {
        const KbLeaf& lf = c.leaves[idx];
        uint64_t p = leaf_pos(lf, c);
        const uint32_t* q = lf.ptr + p;
        uint64_t s = lf.planeStride;
        return {{q[0], q[s]}, {q[2 * s], q[3 * s]}, {q[4 * s], q[5 * s]}};
    }
    case OP_ECONST: {
        const uint32_t* q = c.consts + 6 * idx;
        return {{q[0], q[1]}, {q[2], q[3]}, {q[4], q[5]}};
    }
    default: return e6_lift(get_base(opnd, R, c));
    }
}

// One thread per point t = k n + i of the program (k < ratio). Instructions
// are 5 words: op, dst, a, b, c. See quotient.go for the encoding.
template <int NB, int NE>
__global__ void k_program(const uint32_t* __restrict__ code, int ninstr, const uint32_t* __restrict__ consts,
                          const KbLeaf* __restrict__ leaves, const uint64_t* __restrict__ cancels,
                          uint32_t n, uint32_t ratio, uint64_t stride, const uint32_t* __restrict__ annInv,
                          uint32_t* out, uint64_t outPlane, const uint64_t* __restrict__ outs, uint64_t outsPlane,
                          uint32_t* flag) {
    uint64_t t = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (t >= (uint64_t)n * ratio) return;
    Ctx c{consts, leaves, (uint32_t)(t / n), (uint32_t)(t % n), n, stride};
    Regs<NB, NE> R;
    E6 agg = e6_lift(0);
    for (int pc = 0; pc < ninstr; pc++) {
        const uint32_t* in = code + 5 * pc;
        uint32_t op = in[0], dst = in[1], a = in[2], b = in[3], cc = in[4];
        if (op < 8) {
            uint32_t x = get_base(a, R, c), y = op < 4 ? get_base(b, R, c) : 0, r;
            switch (op) {
            case KB_ADD: r = kb_add(x, y); break;
            case KB_SUB: r = kb_sub(x, y); break;
            case KB_MUL: r = kb_mul(x, y); break;
            case KB_DIV: r = kb_mul(x, kb_inv(y)); break;
            case KB_DOUBLE: r = kb_add(x, x); break;
            case KB_SQUARE: r = kb_mul(x, x); break;
            case KB_NEGATE: r = kb_sub(0, x); break;
            default: r = kb_inv(x); break;  // KB_INVERSE
            }
            R.b[dst] = r;
        } else if (op < 16) {
            E6 x = get_ext(a, R, c), y = op < 12 ? get_ext(b, R, c) : x, r;
            switch (op - 8) {
            case KB_ADD: r = e6_add(x, y); break;
            case KB_SUB: r = e6_sub(x, y); break;
            case KB_MUL: r = e6_mul(x, y); break;
            case KB_DIV: r = e6_mul(x, e6_inv(y)); break;
            case KB_DOUBLE: r = e6_add(x, x); break;
            case KB_SQUARE: r = e6_mul(x, x); break;
            case KB_NEGATE: r = e6_neg(x); break;
            default: r = e6_inv(x); break;
            }
            R.e[dst] = r;
        } else if (op == KB_LIN_SET) {
            R.e[dst] = get_ext((OP_ECONST << 28) | b, R, c);
        } else if (op == KB_LIN_MAC) {
            E6 coef = get_ext((OP_ECONST << 28) | b, R, c);
            R.e[dst] = e6_add(R.e[dst], e6_scale(coef, get_base(cc, R, c)));
        } else if (op == KB_STORE || op == KB_ADDTO) {
            uint32_t* o = (uint32_t*)outs[dst] + t;
            E6 v = get_ext(a, R, c);
            if (op == KB_ADDTO) {
                E6 w{{o[0], o[outsPlane]}, {o[2 * outsPlane], o[3 * outsPlane]}, {o[4 * outsPlane], o[5 * outsPlane]}};
                v = e6_add(w, v);
            }
            o[0] = v.b0.a0; o[outsPlane] = v.b0.a1; o[2 * outsPlane] = v.b1.a0;
            o[3 * outsPlane] = v.b1.a1; o[4 * outsPlane] = v.b2.a0; o[5 * outsPlane] = v.b2.a1;
        } else if (op == KB_CHECK) {
            if (e6_is_zero(get_ext(a, R, c)) && !e6_is_zero(get_ext(cc, R, c))) atomicMin(flag, (uint32_t)t);
        } else {  // KB_ACC: agg += coef * root * cancellation
            E6 coef = get_ext((OP_ECONST << 28) | b, R, c);
            uint32_t ak = a >> 28;
            bool baseRoot = ak == OP_BREG || ak == OP_BLEAF || ak == OP_BCONST;
            if (baseRoot) {
                uint32_t v = get_base(a, R, c);
                if (cc != 0xffffffffu) v = kb_mul(v, ((const uint32_t*)cancels[cc])[c.k * stride + c.i]);
                agg = e6_add(agg, e6_scale(coef, v));
            } else {
                E6 v = get_ext(a, R, c);
                if (cc != 0xffffffffu) v = e6_scale(v, ((const uint32_t*)cancels[cc])[c.k * stride + c.i]);
                agg = e6_add(agg, e6_mul(coef, v));
            }
        }
    }
    if (!out) return;
    if (annInv) agg = e6_scale(agg, annInv[c.k]);
    out[0 * outPlane + t] = agg.b0.a0;
    out[1 * outPlane + t] = agg.b0.a1;
    out[2 * outPlane + t] = agg.b1.a0;
    out[3 * outPlane + t] = agg.b1.a1;
    out[4 * outPlane + t] = agg.b2.a0;
    out[5 * outPlane + t] = agg.b2.a1;
}

// e6 helpers for tests: out = op(a, b) elementwise over count AoS elements.
__global__ void k_e6_test(const uint32_t* a, const uint32_t* b, uint32_t* out, uint64_t count, int op) {
    uint64_t i = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= count) return;
    const uint32_t* p = a + 6 * i;
    const uint32_t* q = b + 6 * i;
    E6 x{{p[0], p[1]}, {p[2], p[3]}, {p[4], p[5]}}, y{{q[0], q[1]}, {q[2], q[3]}, {q[4], q[5]}}, r;
    switch (op) {
    case 0: r = e6_mul(x, y); break;
    case 1: r = e6_inv(x); break;
    default: r = e6_lift(kb_inv(x.b0.a0)); break;
    }
    uint32_t* o = out + 6 * i;
    o[0] = r.b0.a0; o[1] = r.b0.a1; o[2] = r.b1.a0; o[3] = r.b1.a1; o[4] = r.b2.a0; o[5] = r.b2.a1;
}

// Inclusive prefix sums of ncols columns of n words (field addition), stride
// apart: pass 1 scans blocks of 1024 and records their totals, pass 2 scans
// the totals (one block per column, n/1024 of them at most 1024), pass 3 adds
// the earlier totals to every block.
#define SCAN_B 1024
__device__ __forceinline__ uint32_t block_scan(uint32_t v, uint32_t* sh) {
    int t = threadIdx.x;
    sh[t] = v;
    __syncthreads();
    for (int o = 1; o < SCAN_B; o <<= 1) {
        uint32_t w = t >= o ? sh[t - o] : 0;
        __syncthreads();
        sh[t] = kb_add(sh[t], w);
        __syncthreads();
    }
    return sh[t];
}
__global__ void k_scan_blocks(uint32_t* x, uint64_t stride, uint32_t n, uint32_t* totals, uint32_t nblk) {
    __shared__ uint32_t sh[SCAN_B];
    uint32_t i = blockIdx.x * SCAN_B + threadIdx.x;
    uint32_t* col = x + blockIdx.y * stride;
    uint32_t v = block_scan(i < n ? col[i] : 0, sh);
    if (i < n) col[i] = v;
    if (threadIdx.x == SCAN_B - 1) totals[blockIdx.y * nblk + blockIdx.x] = v;
}
__global__ void k_scan_totals(uint32_t* totals, uint32_t nblk) {
    __shared__ uint32_t sh[SCAN_B];
    uint32_t* tc = totals + blockIdx.x * nblk;
    uint32_t v = block_scan(threadIdx.x < nblk ? tc[threadIdx.x] : 0, sh);
    if (threadIdx.x < nblk) tc[threadIdx.x] = v;
}
__global__ void k_scan_add(uint32_t* x, uint64_t stride, uint32_t n, const uint32_t* totals, uint32_t nblk) {
    uint32_t i = blockIdx.x * SCAN_B + threadIdx.x;
    if (blockIdx.x == 0 || i >= n) return;
    uint32_t* col = x + blockIdx.y * stride;
    col[i] = kb_add(col[i], totals[blockIdx.y * nblk + blockIdx.x - 1]);
}

// z[l][k] -= (k+1)·c[l] for the six planes of an extension column, with
// (k+1) in Montgomery form: kb_mul(k+1, r2) where r2 = 2^64 mod p.
__global__ void k_sub_ramp(uint32_t* z, uint64_t plane, uint32_t n, const uint32_t* c, uint32_t r2) {
    uint32_t k = blockIdx.x * blockDim.x + threadIdx.x;
    if (k >= n) return;
    uint32_t m = kb_mul(k + 1, r2);
    E6 cc{{c[0], c[1]}, {c[2], c[3]}, {c[4], c[5]}};
    E6 r = e6_scale(cc, m);
    uint32_t v[6] = {r.b0.a0, r.b0.a1, r.b1.a0, r.b1.a1, r.b2.a0, r.b2.a1};
#pragma unroll
    for (int l = 0; l < 6; l++) z[l * plane + k] = kb_sub(z[l * plane + k], v[l]);
}

extern "C" {

int kb_prefix_sum(uint32_t* x, uint64_t stride, int ncols, uint32_t n, uint32_t* totals, int s) {
    uint32_t nblk = (n + SCAN_B - 1) / SCAN_B;
    if (nblk > SCAN_B) { kb_fail(cudaErrorInvalidValue, "kb_prefix_sum: column too long"); return 1; }
    k_scan_blocks<<<dim3(nblk, ncols), SCAN_B, 0, kb_stream(s)>>>(x, stride, n, totals, nblk);
    CKL("k_scan_blocks");
    if (nblk > 1) {
        k_scan_totals<<<ncols, SCAN_B, 0, kb_stream(s)>>>(totals, nblk);
        CKL("k_scan_totals");
        k_scan_add<<<dim3(nblk, ncols), SCAN_B, 0, kb_stream(s)>>>(x, stride, n, totals, nblk);
        CKL("k_scan_add");
    }
    return 0;
}

int kb_sub_ramp(uint32_t* z, uint64_t plane, uint32_t n, const uint32_t* c, uint32_t r2, int s) {
    k_sub_ramp<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(z, plane, n, c, r2);
    CKL("k_sub_ramp");
    return 0;
}

int kb_mul_table(uint32_t* dst, const uint32_t* src, uint64_t stride, int ncols, uint32_t n, const uint32_t* table, int s) {
    if (ncols == 0) return 0;
    k_mul_table<<<dim3(blocks_for(n, 256), ncols), 256, 0, kb_stream(s)>>>(dst, src, stride, n, table);
    CKL("k_mul_table");
    return 0;
}

int kb_aos_to_planar(const uint32_t* src, uint32_t* dst, uint64_t planeStride, uint32_t n, int s) {
    k_aos_to_planar<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(src, dst, planeStride, n);
    CKL("k_aos_to_planar");
    return 0;
}

int kb_planar_to_aos(const uint32_t* src, uint64_t planeStride, uint32_t* dst, uint32_t n, int s) {
    k_planar_to_aos<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(src, planeStride, dst, n);
    CKL("k_planar_to_aos");
    return 0;
}

int kb_selector(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw, const uint32_t* num,
                uint32_t omegaP, int s) {
    k_selector<<<blocks_for((uint64_t)n * R, 256), 256, 0, kb_stream(s)>>>(out, n, R, shifts, pw, num, omegaP);
    CKL("k_selector");
    return 0;
}

int kb_cancellation(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw,
                    const uint32_t* roots, int nroots, int s) {
    k_cancellation<<<blocks_for((uint64_t)n * R, 256), 256, 0, kb_stream(s)>>>(out, n, R, shifts, pw, roots, nroots);
    CKL("k_cancellation");
    return 0;
}

int kb_combine_shares(const uint32_t* agg, uint64_t aggPlane, uint32_t* shares, uint64_t sharePlane, uint64_t shareStride,
                      uint32_t n, int ratio, const uint32_t* coefs, int s) {
    k_combine_shares<<<dim3(blocks_for(n, 256), ratio, 6), 256, 0, kb_stream(s)>>>(agg, aggPlane, shares, sharePlane,
                                                                                  shareStride, n, ratio, coefs);
    CKL("k_combine_shares");
    return 0;
}

int kb_add_words(uint32_t* dst, const uint32_t* src, uint64_t count, int s) {
    k_add<<<blocks_for(count, 256), 256, 0, kb_stream(s)>>>(dst, src, count);
    CKL("k_add");
    return 0;
}

int kb_program(const uint32_t* code, int ninstr, const uint32_t* consts, const KbLeaf* leaves, const uint64_t* cancels,
               int nbBase, int nbExt, uint32_t n, uint32_t ratio, uint64_t stride, const uint32_t* annInv,
               uint32_t* out, uint64_t outPlane, const uint64_t* outs, uint64_t outsPlane, uint32_t* flag, int s) {
    uint64_t N = (uint64_t)n * ratio;
    const int T = 128;
#define LAUNCH(B, E)                                                                                          \
    if (nbBase <= B && nbExt <= E) {                                                                          \
        k_program<B, E><<<blocks_for(N, T), T, 0, kb_stream(s)>>>(code, ninstr, consts, leaves, cancels, n,   \
                                                                  ratio, stride, annInv, out, outPlane,       \
                                                                  outs, outsPlane, flag);                     \
        CKL("k_program");                                                                                     \
        return 0;                                                                                             \
    }
    LAUNCH(8, 8)
    LAUNCH(32, 32)
    LAUNCH(128, 64)
    LAUNCH(512, 256)
#undef LAUNCH
    kb_fail(cudaErrorInvalidValue, "kb_program: too many registers");
    return 1;
}

int kb_e6_test(const uint32_t* a, const uint32_t* b, uint32_t* out, uint64_t count, int op, int s) {
    k_e6_test<<<blocks_for(count, 128), 128, 0, kb_stream(s)>>>(a, b, out, count, op);
    CKL("k_e6_test");
    return 0;
}

}  // extern "C"

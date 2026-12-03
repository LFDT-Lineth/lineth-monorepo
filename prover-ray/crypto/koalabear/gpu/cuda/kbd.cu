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

extern "C" {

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

int kb_deep_points(const uint32_t* g, uint32_t n, int logn, const KbDeepPoint* pts, int npts, const uint32_t* dbi,
                   uint32_t* evals, const uint32_t* running, const uint32_t* alphaTop, int init, int s) {
    k_deep_points<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(g, n, logn, pts, npts, dbi, evals, running, alphaTop,
                                                                 init);
    CKL("k_deep_points");
    return 0;
}

}  // extern "C"

// CUDA kernels for the KoalaBear FRI commit: rate-2 Reed-Solomon encoding
// and Poseidon2 (width 16) Merkle hashing, bit-identical to the Go code in
// crypto/koalabear/fri. Field elements stay in gnark-crypto's Montgomery form
// (R = 2^32), fully reduced, so that device and host buffers hold the same
// bits.
//
// Build: see ../Makefile. Used only behind the `gpu` Go build tag.

#include <cstdint>
#include <cstdio>
#include <cuda_runtime.h>

#include "kb_field.cuh"
#include "kb.h"

// ------------------------------------------------------------ poseidon2 ---

// Round keys, 27 rounds x 16 (partial rounds use entry 0 only), and the
// internal diagonal, in Montgomery form; set by kb_set_constants.
__constant__ uint32_t c_rk[27 * 16];
__constant__ uint32_t c_diag[16];

__device__ __forceinline__ void m4(uint32_t* s) {
    uint32_t t01 = kb_add(s[0], s[1]);
    uint32_t t23 = kb_add(s[2], s[3]);
    uint32_t t0123 = kb_add(t01, t23);
    uint32_t t01123 = kb_add(t0123, s[1]);
    uint32_t t01233 = kb_add(t0123, s[3]);
    uint32_t n3 = kb_add(kb_add(s[0], s[0]), t01233);
    uint32_t n1 = kb_add(kb_add(s[2], s[2]), t01123);
    s[0] = kb_add(t01, t01123);
    s[2] = kb_add(t23, t01233);
    s[1] = n1;
    s[3] = n3;
}

__device__ __forceinline__ void mat_external(uint32_t* s) {
#pragma unroll
    for (int i = 0; i < 4; i++) m4(s + 4 * i);
    uint32_t t[4];
#pragma unroll
    for (int k = 0; k < 4; k++)
        t[k] = kb_add(kb_add(s[k], s[4 + k]), kb_add(s[8 + k], s[12 + k]));
#pragma unroll
    for (int i = 0; i < 4; i++)
#pragma unroll
        for (int k = 0; k < 4; k++) s[4 * i + k] = kb_add(s[4 * i + k], t[k]);
}

// x * 2^-k mod p, for 1 <= k <= 24. As p = 1 mod 2^24, m = -x mod 2^k makes
// x + m p divisible by 2^k, and (x + m p) / 2^k < p + 2^(31-k) needs at most
// one subtraction. Works on Montgomery forms as on plain values (it is a
// multiplication by a constant).
__device__ __forceinline__ uint32_t kb_div2k(uint32_t x, int k) {
    uint64_t m = (uint64_t)((0u - x) & ((1u << k) - 1));
    uint32_t r = (uint32_t)(((uint64_t)x + m * KB_P) >> k);
    return min(r, r - KB_P);
}

// Internal layer: s_i <- sum + d_i s_i with gnark-crypto's diag16
// [-2, 1, 2, 1/2, 3, 4, -1/2, -3, -4, 1/2^8, 1/8, 1/2^24, -1/2^8, -1/8, -1/16, -1/2^24].
__device__ __forceinline__ void mat_internal(uint32_t* s) {
    uint32_t sum = s[0];
#pragma unroll
    for (int i = 1; i < 16; i++) sum = kb_add(sum, s[i]);
    uint32_t t;
    t = kb_add(s[0], s[0]);           s[0] = kb_sub(sum, t);
                                      s[1] = kb_add(sum, s[1]);
    t = kb_add(s[2], s[2]);           s[2] = kb_add(sum, t);
                                      s[3] = kb_add(sum, kb_div2k(s[3], 1));
    t = kb_add(kb_add(s[4], s[4]), s[4]); s[4] = kb_add(sum, t);
    t = kb_add(s[5], s[5]); t = kb_add(t, t); s[5] = kb_add(sum, t);
                                      s[6] = kb_sub(sum, kb_div2k(s[6], 1));
    t = kb_add(kb_add(s[7], s[7]), s[7]); s[7] = kb_sub(sum, t);
    t = kb_add(s[8], s[8]); t = kb_add(t, t); s[8] = kb_sub(sum, t);
    s[9]  = kb_add(sum, kb_div2k(s[9], 8));
    s[10] = kb_add(sum, kb_div2k(s[10], 3));
    s[11] = kb_add(sum, kb_div2k(s[11], 24));
    s[12] = kb_sub(sum, kb_div2k(s[12], 8));
    s[13] = kb_sub(sum, kb_div2k(s[13], 3));
    s[14] = kb_sub(sum, kb_div2k(s[14], 4));
    s[15] = kb_sub(sum, kb_div2k(s[15], 24));
}

__device__ __forceinline__ uint32_t cube(uint32_t x) { return kb_mul(kb_mul(x, x), x); }

__device__ __forceinline__ void full_round(uint32_t* s, int r) {
#pragma unroll
    for (int i = 0; i < 16; i++) s[i] = cube(kb_add(s[i], c_rk[r * 16 + i]));
    mat_external(s);
}

__device__ void permute(uint32_t* s) {
    mat_external(s);
#pragma unroll
    for (int r = 0; r < 3; r++) full_round(s, r);
#pragma unroll
    for (int r = 3; r < 24; r++) {
        s[0] = cube(kb_add(s[0], c_rk[r * 16]));
        mat_internal(s);
    }
#pragma unroll
    for (int r = 24; r < 27; r++) full_round(s, r);
}

// st <- Compress(st, blk) = Perm(st || blk)[8:16] + blk (gnark vortex).
__device__ __forceinline__ void compress(uint32_t* st, const uint32_t* blk) {
    uint32_t x[16];
#pragma unroll
    for (int i = 0; i < 8; i++) { x[i] = st[i]; x[8 + i] = blk[i]; }
    permute(x);
#pragma unroll
    for (int i = 0; i < 8; i++) st[i] = kb_add(x[8 + i], blk[i]);
}

__global__ void k_permute(const uint32_t* in, uint32_t* out, uint64_t count) {
    uint64_t i = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= count) return;
    uint32_t s[16];
#pragma unroll
    for (int k = 0; k < 16; k++) s[k] = in[i * 16 + k];
    permute(s);
#pragma unroll
    for (int k = 0; k < 16; k++) out[i * 16 + k] = s[k];
}

__global__ void k_compress(const uint32_t* left, const uint32_t* right, uint32_t* out, uint64_t count) {
    uint64_t i = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= count) return;
    uint32_t st[8], blk[8];
#pragma unroll
    for (int k = 0; k < 8; k++) { st[k] = left[i * 8 + k]; blk[k] = right[i * 8 + k]; }
    compress(st, blk);
#pragma unroll
    for (int k = 0; k < 8; k++) out[i * 8 + k] = st[k];
}

// ----------------------------------------------------------------- leaves ---

// leaf_digest digests leaf j of a group into st, as fri's hashSizedLeaves does: the
// Merkle-Damgard chain, from a zero state, over the element stream
// header(3) || row r0 || [row r1], blocked by 8 with the last partial block
// left-padded with zeros. A row is the group's W stream columns in order
// (base columns, then the 6 limbs of each extension column). Paired leaves
// digest rows 2j and 2j+1, unpaired ones row j.
__device__ void leaf_digest(const uint32_t* const* cols, int W, int paired,
                            uint32_t h0, uint32_t h1, uint32_t h2, uint32_t j, uint32_t* st) {
    const int S = 3 + (paired ? 2 : 1) * W;
    const int rem = S & 7;
    const int pad = (8 - rem) & 7;
    const int front = S - rem;
    const int padded = S + pad;
    const uint32_t r0 = paired ? 2 * j : j;

#pragma unroll
    for (int k = 0; k < 8; k++) st[k] = 0;
    for (int b = 0; b < padded; b += 8) {
        uint32_t blk[8];
#pragma unroll
        for (int k = 0; k < 8; k++) {
            int dp = b + k;
            int p;
            if (dp < front) p = dp;
            else if (dp < front + pad) p = -1;  // left padding of the final block
            else p = dp - pad;
            uint32_t v = 0;
            if (p >= 0) {
                if (p < 3) v = p == 0 ? h0 : (p == 1 ? h1 : h2);
                else {
                    int q = p - 3;
                    int row = q >= W;
                    v = cols[q - row * W][r0 + row];
                }
            }
            blk[k] = v;
        }
        compress(st, blk);
    }
}

// k_hash_leaf_jobs runs every leaf-hashing job of a commit in one launch, so
// that the long serial chains of narrow, wide-leaved groups overlap the
// others. Job jb owns blocks [blockStart, next job's blockStart); its leaf j
// digests groups g0..g0+ng-1 (leaf_digest) and chains them in order, as
// fri's compressInto:
// out[j] = digest(g0), then out[j] = Compress(out[j], digest(g)).
__global__ void k_hash_leaf_jobs(const KbLeafJob* __restrict__ jobs, int njobs,
                                 const KbLeafGroup* __restrict__ groups) {
    int lo = 0, hi = njobs - 1;
    while (lo < hi) {  // last job with blockStart <= blockIdx.x
        int mid = (lo + hi + 1) >> 1;
        if (jobs[mid].blockStart <= blockIdx.x) lo = mid;
        else hi = mid - 1;
    }
    const KbLeafJob jb = jobs[lo];
    uint32_t j = (blockIdx.x - jb.blockStart) * blockDim.x + threadIdx.x;
    if (j >= jb.nLeaves) return;
    uint32_t acc[8];
    for (uint32_t g = 0; g < jb.ng; g++) {
        const KbLeafGroup gr = groups[jb.g0 + g];
        uint32_t st[8];
        leaf_digest(gr.cols, (int)gr.W, (int)jb.paired, gr.h0, gr.h1, gr.h2, j, st);
        if (g == 0) {
#pragma unroll
            for (int k = 0; k < 8; k++) acc[k] = st[k];
        } else {
            compress(acc, st);
        }
    }
    uint32_t* o = jb.out + (uint64_t)j * 8;
#pragma unroll
    for (int k = 0; k < 8; k++) o[k] = acc[k];
}

// k_tree_level computes the L nodes of one level at heap positions
// [L-1, 2L-1): node = Compress(left, right), then each injected digest of the
// level chained in order.
__global__ void k_tree_level(uint32_t* nodes, uint32_t L, const uint32_t* const* inj, int nInj) {
    uint32_t j = blockIdx.x * blockDim.x + threadIdx.x;
    if (j >= L) return;
    uint64_t k = (uint64_t)L - 1 + j;
    uint32_t st[8], blk[8];
#pragma unroll
    for (int i = 0; i < 8; i++) { st[i] = nodes[(2 * k + 1) * 8 + i]; blk[i] = nodes[(2 * k + 2) * 8 + i]; }
    compress(st, blk);
    for (int t = 0; t < nInj; t++) {
#pragma unroll
        for (int i = 0; i < 8; i++) blk[i] = inj[t][(uint64_t)j * 8 + i];
        compress(st, blk);
    }
#pragma unroll
    for (int i = 0; i < 8; i++) nodes[k * 8 + i] = st[i];
}

// -------------------------------------------------------------------- NTT ---

__device__ __forceinline__ uint32_t bitrev(uint32_t i, int logn) {
    return logn == 0 ? 0 : (__brev(i) >> (32 - logn));
}

// k_spread writes, for every input column, the bit-reversed plaintext into
// both halves of its codeword (the rate-2 fast path of fri's EncodeInto: the
// first half is final, the second is then transformed in place). Input: nBase
// base columns [n] then nExt extension columns stored as gnark E6 [n][6].
// Output: column-major codewords of N = 2n, the base columns then the six
// limbs of each extension column.
__global__ void k_spread(const uint32_t* in, uint32_t* out, int logn, int nBase) {
    uint32_t n = 1u << logn;
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) return;
    uint32_t c = blockIdx.y;
    uint64_t N = 2ull * n;
    uint32_t r = bitrev(i, logn);
    if ((int)c < nBase) {
        uint32_t v = in[(uint64_t)c * n + i];
        out[c * N + r] = v;
        out[c * N + n + r] = v;
    } else {
        uint32_t e = c - nBase;
        const uint32_t* src = in + (uint64_t)nBase * n + ((uint64_t)e * n + i) * 6;
#pragma unroll
        for (int l = 0; l < 6; l++) {
            uint64_t oc = (uint64_t)nBase + 6ull * e + l;
            out[oc * N + r] = src[l];
            out[oc * N + n + r] = src[l];
        }
    }
}

// k_spread_tiled is k_spread for logn >= 10, coalesced on both sides: the
// index is split as (hi:5, mid:logn-10, lo:5), whose bit reversal is
// (rev lo, rev mid, rev hi); a block transposes the 32x32 (hi, lo) tile of
// one mid through shared memory. Output column c reads base column c, or
// limb l of extension column e (stride 6) for c = nBase + 6e + l.
__global__ void k_spread_tiled(const uint32_t* in, uint32_t* out, int logn, int nBase) {
    __shared__ uint32_t tile[32][33];
    const int m = logn - 10;
    const uint32_t n = 1u << logn;
    const uint64_t N = 2ull * n;
    const uint32_t mid = blockIdx.x;
    const uint32_t c = blockIdx.y;
    const uint32_t* src;
    uint32_t stride;
    if ((int)c < nBase) {
        src = in + (uint64_t)c * n;
        stride = 1;
    } else {
        uint32_t e = (c - nBase) / 6, l = (c - nBase) % 6;
        src = in + (uint64_t)nBase * n + (uint64_t)e * n * 6 + l;
        stride = 6;
    }
    const uint32_t tx = threadIdx.x, ty = threadIdx.y;
    for (uint32_t hi = ty; hi < 32; hi += 8) {
        uint32_t i = (hi << (m + 5)) | (mid << 5) | tx;
        tile[hi][tx] = src[(uint64_t)i * stride];
    }
    __syncthreads();
    const uint32_t rmid = m == 0 ? 0 : (__brev(mid) >> (32 - m));
    uint32_t* dst = out + (uint64_t)c * N;
    const uint32_t hi = __brev(tx) >> 27;
    for (uint32_t oh = ty; oh < 32; oh += 8) {
        uint32_t lo = __brev(oh) >> 27;
        uint32_t o = (oh << (m + 5)) | (rmid << 5) | tx;
        uint32_t v = tile[hi][lo];
        dst[o] = v;
        dst[n + o] = v;
    }
}

#ifndef NTT_SMEM_LOG
#define NTT_SMEM_LOG 12
#endif
#ifndef NTT_THREADS
#define NTT_THREADS 512
#endif

// k_ntt_pass runs the radix-2 stages of one bit window [lo, lo+L) of a size-2^logn
// transform on every column, in shared memory. A block holds 2^L window values
// for 2^c consecutive values of the bits below the window, for coalescing.
// dif: Gentleman-Sande butterflies, bits from high to low (natural in,
// bit-reversed out); else Cooley-Tukey, bits from low to high (bit-reversed
// in, natural out). The butterfly on bit p at index i (bit p clear) uses
// tw[(i mod 2^p) << (logn-1-p)], tw holding the n/2 first powers of the root.
// post, if set, multiplies every output value by post[index] on store; src,
// if set, is read in place of data (same column stride), and pre, if set,
// multiplies every input value by pre[index] on load.
__global__ void k_ntt_pass(uint32_t* data, uint64_t colStride, int logn, int lo, int L, int c,
                           int dif, const uint32_t* __restrict__ tw, const uint32_t* __restrict__ post,
                           const uint32_t* src, const uint32_t* __restrict__ pre) {
    __shared__ uint32_t s[1 << NTT_SMEM_LOG];
    const uint32_t E = 1u << (L + c);
    const int lgBits = lo - c;
    const uint32_t b = blockIdx.x;
    const uint32_t lowgrp = b & ((1u << lgBits) - 1);
    const uint32_t hi = b >> lgBits;
    uint32_t* x = data + (uint64_t)blockIdx.y * colStride;
    const uint32_t cmask = (1u << c) - 1;
    const uint32_t base = (hi << (lo + L)) | (lowgrp << c);

    const uint32_t* xs = src ? src + (uint64_t)blockIdx.y * colStride : x;
    if (pre) {
        for (uint32_t e = threadIdx.x; e < E; e += blockDim.x) {
            uint32_t i = base | ((e >> c) << lo) | (e & cmask);
            s[e] = kb_mul(xs[i], pre[i]);
        }
    } else {
        for (uint32_t e = threadIdx.x; e < E; e += blockDim.x)
            s[e] = xs[base | ((e >> c) << lo) | (e & cmask)];
    }
    __syncthreads();

    const uint32_t nb = E >> 1;
    for (int st = 0; st < L; st++) {
        const int q = dif ? (L - 1 - st) : st;
        const int p = lo + q;
        const uint32_t qmask = (1u << q) - 1;
        const uint32_t pmask = (1u << p) - 1;
        const int twShift = logn - 1 - p;
        for (uint32_t t = threadIdx.x; t < nb; t += blockDim.x) {
            uint32_t lowc = t & cmask;
            uint32_t wr = t >> c;
            uint32_t w0 = ((wr >> q) << (q + 1)) | (wr & qmask);
            uint32_t e0 = (w0 << c) | lowc;
            uint32_t e1 = e0 | (1u << (q + c));
            uint32_t idx0 = base | (w0 << lo) | lowc;
            uint32_t w = tw[(idx0 & pmask) << twShift];
            uint32_t a = s[e0], bb = s[e1];
            if (dif) {
                s[e0] = kb_add(a, bb);
                s[e1] = kb_mul(kb_sub(a, bb), w);
            } else {
                uint32_t m = kb_mul(bb, w);
                s[e0] = kb_add(a, m);
                s[e1] = kb_sub(a, m);
            }
        }
        __syncthreads();
    }

    for (uint32_t e = threadIdx.x; e < E; e += blockDim.x) {
        uint32_t idx = base | ((e >> c) << lo) | (e & cmask);
        uint32_t v = s[e];
        if (post) v = kb_mul(v, post[idx]);
        x[idx] = v;
    }
}

// ---------------------------------------------------------------- host API ---

static cudaStream_t g_streams[4];
static cudaEvent_t g_events[4];
static char g_err[512];

static int check(cudaError_t e, const char* what) {
    if (e != cudaSuccess) {
        snprintf(g_err, sizeof g_err, "%s: %s", what, cudaGetErrorString(e));
        return 1;
    }
    return 0;
}

#define CK(x) do { if (check((x), #x)) return 1; } while (0)
#define CKL(what) do { if (check(cudaGetLastError(), what)) return 1; } while (0)

cudaStream_t kb_stream(int s) { return g_streams[s]; }
int kb_fail(cudaError_t e, const char* what) { return check(e, what); }

extern "C" {

const char* kb_last_error() { return g_err; }

int kb_init() {
    for (int i = 0; i < 4; i++) {
        CK(cudaStreamCreateWithFlags(&g_streams[i], cudaStreamNonBlocking));
        CK(cudaEventCreateWithFlags(&g_events[i], cudaEventDisableTiming));
    }
    return 0;
}

int kb_device_name(char* buf, int len) {
    cudaDeviceProp p;
    CK(cudaGetDeviceProperties(&p, 0));
    snprintf(buf, len, "%s (sm_%d%d, %d SMs, %.1f GiB)", p.name, p.major, p.minor,
             p.multiProcessorCount, p.totalGlobalMem / 1073741824.0);
    return 0;
}

int kb_set_constants(const uint32_t* rk, const uint32_t* diag) {
    CK(cudaMemcpyToSymbol(c_rk, rk, sizeof(uint32_t) * 27 * 16));
    CK(cudaMemcpyToSymbol(c_diag, diag, sizeof(uint32_t) * 16));
    return 0;
}

// kb_malloc clears the error a failed cudaMalloc leaves as the thread's last
// error: the caller may free cached buffers and retry, and a stale "out of
// memory" would otherwise fail the next kernel launch's check.
int kb_malloc(void** p, size_t bytes) {
    cudaError_t e = cudaMalloc(p, bytes);
    if (e != cudaSuccess) cudaGetLastError();
    CK(e);
    return 0;
}
int kb_free(void* p) { CK(cudaFree(p)); return 0; }
int kb_host_alloc(void** p, size_t bytes) { CK(cudaHostAlloc(p, bytes, cudaHostAllocDefault)); return 0; }
int kb_host_free(void* p) { CK(cudaFreeHost(p)); return 0; }
int kb_memset(void* p, size_t bytes, int s) { CK(cudaMemsetAsync(p, 0, bytes, g_streams[s])); return 0; }
int kb_d2d(void* dst, const void* src, size_t bytes, int s) {
    CK(cudaMemcpyAsync(dst, src, bytes, cudaMemcpyDeviceToDevice, g_streams[s]));
    return 0;
}
int kb_mem_info(size_t* freeBytes, size_t* totalBytes) { CK(cudaMemGetInfo(freeBytes, totalBytes)); return 0; }

int kb_h2d(void* dst, const void* src, size_t bytes, int s) {
    CK(cudaMemcpyAsync(dst, src, bytes, cudaMemcpyHostToDevice, g_streams[s]));
    return 0;
}
int kb_d2h(void* dst, const void* src, size_t bytes, int s) {
    CK(cudaMemcpyAsync(dst, src, bytes, cudaMemcpyDeviceToHost, g_streams[s]));
    return 0;
}
// Blocking copies, for pageable (Go heap) memory. They run on the compute
// stream and wait for it: a plain cudaMemcpy runs on the legacy stream, which
// does not order with the non-blocking streams, and a pageable host-to-device
// cudaMemcpy may return before its DMA has landed, so a kernel queued next
// on the compute stream could read stale data.
int kb_h2d_sync(void* dst, const void* src, size_t bytes) {
    CK(cudaMemcpyAsync(dst, src, bytes, cudaMemcpyHostToDevice, g_streams[1]));
    CK(cudaStreamSynchronize(g_streams[1]));
    return 0;
}
int kb_d2h_sync(void* dst, const void* src, size_t bytes) {
    CK(cudaMemcpyAsync(dst, src, bytes, cudaMemcpyDeviceToHost, g_streams[1]));
    CK(cudaStreamSynchronize(g_streams[1]));
    return 0;
}

int kb_sync(int s) { CK(cudaStreamSynchronize(g_streams[s])); return 0; }
int kb_device_sync() { CK(cudaDeviceSynchronize()); return 0; }
// Stream waiter waits for the work queued so far on stream signaler.
int kb_wait(int waiter, int signaler) {
    CK(cudaEventRecord(g_events[signaler], g_streams[signaler]));
    CK(cudaStreamWaitEvent(g_streams[waiter], g_events[signaler], 0));
    return 0;
}

int kb_permute(const uint32_t* in, uint32_t* out, uint64_t count, int s) {
    k_permute<<<(unsigned)((count + 127) / 128), 128, 0, g_streams[s]>>>(in, out, count);
    CKL("k_permute");
    return 0;
}

int kb_compress(const uint32_t* l, const uint32_t* r, uint32_t* out, uint64_t count, int s) {
    k_compress<<<(unsigned)((count + 127) / 128), 128, 0, g_streams[s]>>>(l, r, out, count);
    CKL("k_compress");
    return 0;
}

int kb_spread(const uint32_t* in, uint32_t* out, int logn, int nBase, int nExt, int s) {
    if (nBase + nExt == 0) return 0;
    uint32_t n = 1u << logn;
    if (logn >= 10) {
        dim3 grid(1u << (logn - 10), nBase + 6 * nExt);
        k_spread_tiled<<<grid, dim3(32, 8), 0, g_streams[s]>>>(in, out, logn, nBase);
        CKL("k_spread_tiled");
        return 0;
    }
    dim3 grid((n + 255) / 256, nBase + nExt);
    k_spread<<<grid, 256, 0, g_streams[s]>>>(in, out, logn, nBase);
    CKL("k_spread");
    return 0;
}

// kb_ntt transforms ncols columns of 2^logn values, colStride apart, in place.
// dif: natural -> bit-reversed with Gentleman-Sande; else bit-reversed ->
// natural with Cooley-Tukey. post (may be null) scales the natural-order
// output by post[i]; only valid with dif == 0.
int kb_ntt(uint32_t* data, uint64_t colStride, int ncols, int logn, int dif,
           const uint32_t* tw, const uint32_t* post, int s) {
    return kb_ntt_from(data, nullptr, nullptr, colStride, ncols, logn, dif, tw, post, s);
}

// kb_ntt_from is kb_ntt of the columns of src (same stride) scaled by pre
// (both may be null), written to data: the first pass reads src and scales.
int kb_ntt_from(uint32_t* data, const uint32_t* src, const uint32_t* pre, uint64_t colStride, int ncols, int logn,
                int dif, const uint32_t* tw, const uint32_t* post, int s) {
    if (logn == 0 || ncols == 0) {
        if (post && ncols) {
            // size 1: the transform is the identity, only the scale applies.
            // Done on the host side by the caller (post[0] is 1/1 * g^0 = 1).
        }
        return 0;
    }
    // Bit windows: the one at lo = 0 takes up to NTT_SMEM_LOG bits, the
    // others share the rest evenly, each at most NTT_SMEM_LOG - 3 bits so that
    // a block still covers 8 consecutive indices (one 32-byte sector).
    int first = logn < NTT_SMEM_LOG ? logn : NTT_SMEM_LOG;
    int rest = logn - first;
    int maxw = NTT_SMEM_LOG - 3;
    int nrest = (rest + maxw - 1) / maxw;
    int wlo[8], wL[8], nw = 0;
    wlo[nw] = 0; wL[nw] = first; nw++;
    int lo = first;
    for (int k = 0; k < nrest; k++) {
        int L = (rest - (lo - first) + (nrest - k) - 1) / (nrest - k);
        wlo[nw] = lo; wL[nw] = L; nw++;
        lo += L;
    }
    for (int k = 0; k < nw; k++) {
        // DIT goes bottom-up, DIF top-down.
        int w = dif ? nw - 1 - k : k;
        int L = wL[w], wl = wlo[w];
        int c = NTT_SMEM_LOG - L;
        if (c > wl) c = wl;
        unsigned blocks = 1u << (logn - L - c);
        const uint32_t* pp = (!dif && k == nw - 1) ? post : nullptr;
        dim3 grid(blocks, ncols);
        k_ntt_pass<<<grid, NTT_THREADS, 0, g_streams[s]>>>(data, colStride, logn, wl, L, c, dif, tw, pp,
                                                            k == 0 ? src : nullptr, k == 0 ? pre : nullptr);
        CKL("k_ntt_pass");
    }
    return 0;
}

int kb_hash_leaf_jobs(const KbLeafJob* jobs, int njobs, const KbLeafGroup* groups, uint32_t nblocks, int s) {
    if (njobs == 0) return 0;
    k_hash_leaf_jobs<<<nblocks, KB_LEAF_THREADS, 0, g_streams[s]>>>(jobs, njobs, groups);
    CKL("k_hash_leaf_jobs");
    return 0;
}

int kb_tree_level(uint32_t* nodes, uint32_t L, const uint32_t* const* inj, int nInj, int s) {
    k_tree_level<<<(L + 127) / 128, 128, 0, g_streams[s]>>>(nodes, L, inj, nInj);
    CKL("k_tree_level");
    return 0;
}

}  // extern "C"

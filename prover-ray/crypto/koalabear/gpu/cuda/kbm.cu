// Kernels of the lookup multiplicities: a hash join of the looked-up rows (A
// side) against the lookup table (B side), on one device hash table shared by
// every lookup group of a batch. Same field conventions as kb.cu.
//
// The table maps (task, row hash) to the largest union index inserted under
// it, the latest occurrence of a value, as the CPU's join keeps it. A row
// hash is a random linear combination of the row's values (the coefficients
// come from the host), so distinct rows collide with negligible probability,
// as on the CPU.

#include <cstdint>
#include <cuda_runtime.h>

#include "kb_field.cuh"
#include "kbm.h"

extern cudaStream_t kb_stream(int s);
extern int kb_fail(cudaError_t e, const char* what);
#define CKL(what) do { if (kb_fail(cudaGetLastError(), what)) return 1; } while (0)

static unsigned blocks_for(uint64_t n, unsigned t) { return (unsigned)((n + t - 1) / t); }

__device__ __forceinline__ uint32_t lk_read(const KbLkCol& c, uint32_t i) {
    uint32_t j = i + c.shift;
    if (j >= c.n) j -= c.n;
    return c.ptr[j];
}

__device__ __forceinline__ E6 lk_hash(const KbLkFrag& f, uint32_t i, uint32_t one) {
    E6 acc = {{f.konst[0], f.konst[1]}, {f.konst[2], f.konst[3]}, {f.konst[4], f.konst[5]}};
    if (f.head == 1) acc.b0.a0 = kb_add(acc.b0.a0, one);
    else if (f.head == 2) acc.b0.a0 = kb_add(acc.b0.a0, lk_read(f.headSel, i));
    for (uint32_t k = 0; k < f.ncols; k++) {
        const uint32_t* c = f.coefs + 6 * k;
        E6 coef = {{c[0], c[1]}, {c[2], c[3]}, {c[4], c[5]}};
        acc = e6_add(acc, e6_scale(coef, lk_read(f.cols[k], i)));
    }
    return acc;
}

__device__ __forceinline__ uint32_t lk_slot(uint32_t task, const E6& k, uint32_t mask) {
    uint32_t h = task * 0x9E3779B1u;
    h = (h ^ k.b0.a0) * 0x85EBCA6Bu;
    h = (h ^ k.b0.a1) * 0xC2B2AE35u;
    h = (h ^ k.b1.a0) * 0x27D4EB2Fu;
    h ^= h >> 15;
    return h & mask;
}

__device__ __forceinline__ bool lk_same(const volatile uint32_t* sl, uint32_t task, const E6& k) {
    return sl[1] == task && sl[2] == k.b0.a0 && sl[3] == k.b0.a1 && sl[4] == k.b1.a0 && sl[5] == k.b1.a1 &&
           sl[6] == k.b2.a0 && sl[7] == k.b2.a1;
}

// Slot state (word 0): 0 empty, 1 being written, 2 ready.
__global__ void k_lk_insert(uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= f.n) return;
    E6 k = lk_hash(f, i, one);
    uint32_t idx = f.offset + i;
    for (uint32_t s = lk_slot(f.task, k, mask);; s = (s + 1) & mask) {
        uint32_t* sl = table + (uint64_t)KB_LK_SLOT_WORDS * s;
        if (atomicCAS(sl, 0u, 1u) == 0u) {
            sl[1] = f.task;
            sl[2] = k.b0.a0; sl[3] = k.b0.a1; sl[4] = k.b1.a0;
            sl[5] = k.b1.a1; sl[6] = k.b2.a0; sl[7] = k.b2.a1;
            sl[8] = idx;
            __threadfence();
            atomicExch(sl, 2u);
            return;
        }
        volatile uint32_t* v = sl;
        while (v[0] == 1u) {
        }
        __threadfence();
        if (lk_same(v, f.task, k)) {
            atomicMax(sl + 8, idx);
            return;
        }
    }
}

// One thread per row; counts are aggregated per warp, as a small table is hit
// by many rows of a warp at once. Every lane reaches the aggregation, so the
// grid is a whole number of warps and no lane returns early.
__global__ void k_lk_probe(const uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one, uint32_t* counts,
                           uint32_t* errs) {
    uint32_t i = blockIdx.x * blockDim.x + threadIdx.x;
    uint32_t idx = 0xffffffffu;
    if (i < f.n) {
        bool active = true;
        if (f.hasFilter) {
            uint32_t s = lk_read(f.filter, i);
            if (s == 0u) active = false;
            else if (s != one) { errs[0] = 1u; active = false; }
        }
        if (active) {
            E6 k = lk_hash(f, i, one);
            for (uint32_t s = lk_slot(f.task, k, mask);; s = (s + 1) & mask) {
                const uint32_t* sl = table + (uint64_t)KB_LK_SLOT_WORDS * s;
                if (sl[0] == 0u) { errs[1] = 1u; break; }
                if (lk_same(sl, f.task, k)) { idx = sl[8]; break; }
            }
        }
    }
    unsigned peers = __match_any_sync(0xffffffffu, idx);
    if (idx != 0xffffffffu && (int)(__ffs(peers) - 1) == (int)(threadIdx.x & 31))
        atomicAdd(counts + idx, (uint32_t)__popc(peers));
}

__global__ void k_lk_to_field(uint32_t* counts, uint64_t n, uint32_t r2) {
    uint64_t i = (uint64_t)blockIdx.x * blockDim.x + threadIdx.x;
    if (i < n) counts[i] = kb_mul(counts[i], r2);
}

extern "C" {

int kb_lk_insert(uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one, int s) {
    if (f.n == 0) return 0;
    k_lk_insert<<<blocks_for(f.n, 256), 256, 0, kb_stream(s)>>>(table, mask, f, one);
    CKL("k_lk_insert");
    return 0;
}

int kb_lk_probe(const uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one, uint32_t* counts, uint32_t* errs,
                int s) {
    if (f.n == 0) return 0;
    k_lk_probe<<<blocks_for(f.n, 256), 256, 0, kb_stream(s)>>>(table, mask, f, one, counts, errs);
    CKL("k_lk_probe");
    return 0;
}

int kb_lk_to_field(uint32_t* counts, uint64_t n, uint32_t r2, int s) {
    if (n == 0) return 0;
    k_lk_to_field<<<blocks_for(n, 256), 256, 0, kb_stream(s)>>>(counts, n, r2);
    CKL("k_lk_to_field");
    return 0;
}

}  // extern "C"

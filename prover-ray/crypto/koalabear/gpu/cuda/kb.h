// C API of kb.cu. See kb.cu for the semantics of each call. Every call
// returns 0 on success, else 1 with the message in kb_last_error().
#ifndef KB_GPU_H
#define KB_GPU_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

const char* kb_last_error(void);
int kb_init(void);
int kb_device_name(char* buf, int len);
int kb_set_constants(const uint32_t* rk, const uint32_t* diag);

int kb_malloc(void** p, size_t bytes);
int kb_free(void* p);
int kb_host_alloc(void** p, size_t bytes);
int kb_host_free(void* p);
int kb_memset(void* p, size_t bytes, int s);
int kb_d2d(void* dst, const void* src, size_t bytes, int s);
int kb_mem_info(size_t* freeBytes, size_t* totalBytes);
int kb_h2d(void* dst, const void* src, size_t bytes, int s);
int kb_d2h(void* dst, const void* src, size_t bytes, int s);
int kb_h2d_sync(void* dst, const void* src, size_t bytes);
int kb_d2h_sync(void* dst, const void* src, size_t bytes);
int kb_sync(int s);
int kb_device_sync(void);
int kb_wait(int waiter, int signaler);

int kb_permute(const uint32_t* in, uint32_t* out, uint64_t count, int s);
int kb_compress(const uint32_t* l, const uint32_t* r, uint32_t* out, uint64_t count, int s);
int kb_spread(const uint32_t* in, uint32_t* out, int logn, int nBase, int nExt, int s);
int kb_ntt(uint32_t* data, uint64_t colStride, int ncols, int logn, int dif,
           const uint32_t* tw, const uint32_t* post, int s);
int kb_ntt_from(uint32_t* data, const uint32_t* src, const uint32_t* pre, uint64_t colStride, int ncols, int logn,
                int dif, const uint32_t* tw, const uint32_t* post, int s);
// A leaf-hashing job (see k_hash_leaf_jobs), and one of its groups. Layouts
// shared with commit.go.
#define KB_LEAF_THREADS 128
typedef struct {
    const uint32_t* const* cols;  // the group's W stream columns
    uint32_t W, h0, h1, h2;       // width and header
} KbLeafGroup;
typedef struct {
    uint32_t* out;                     // nLeaves digests of 8 words
    uint32_t g0, ng;                   // groups, chained in order
    uint32_t paired, nLeaves;
    uint32_t blockStart, pad;
} KbLeafJob;
int kb_hash_leaf_jobs(const KbLeafJob* jobs, int njobs, const KbLeafGroup* groups, uint32_t nblocks, int s);
int kb_tree_level(uint32_t* nodes, uint32_t L, const uint32_t* const* inj, int nInj, int s);

#ifdef __cplusplus
}
#endif

#endif

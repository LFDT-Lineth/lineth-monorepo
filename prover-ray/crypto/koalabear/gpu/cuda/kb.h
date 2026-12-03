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
int kb_hash_leaves(const uint32_t* const* cols, int W, int paired, uint32_t h0, uint32_t h1, uint32_t h2,
                   uint32_t* out, int chain, uint32_t nLeaves, int s);
int kb_tree_level(uint32_t* nodes, uint32_t L, const uint32_t* const* inj, int nInj, int s);

#ifdef __cplusplus
}
#endif

#endif

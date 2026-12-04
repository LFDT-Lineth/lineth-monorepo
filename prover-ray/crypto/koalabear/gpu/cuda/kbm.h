// C API of kbm.cu: the lookup multiplicities (wiop's lookuptologderivsum
// M columns). Same conventions as kb.h.
#ifndef KB_GPU_M_H
#define KB_GPU_M_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// A base column read by a fragment: row i is ptr[(i + shift) mod n].
typedef struct {
    const uint32_t* ptr;
    uint32_t n;
    uint32_t shift;
} KbLkCol;

// A lookup fragment of n rows. Row i hashes to
//   konst + head_i + sum_k coefs[k] * cols[k][i]
// where head_i is 0 (head 0), 1 (head 1) or headSel[i] (head 2). A table
// fragment (B side) inserts row i under (task, hash) with union index
// offset + i; a looked-up fragment (A side) counts row i, when filter[i] is
// one (or there is no filter), against the entry of (task, hash).
typedef struct {
    const KbLkCol* cols;
    const uint32_t* coefs;  // ncols gnark E6, 6 words each
    uint32_t ncols, n, head, task, offset, hasFilter;
    KbLkCol headSel;
    KbLkCol filter;
    uint32_t konst[6];
} KbLkFrag;

// Slots of the hash table: 10 words each, capacity a power of two.
#define KB_LK_SLOT_WORDS 10

int kb_lk_insert(uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one, int s);
// errs[0] is set to 1 when a filter is neither 0 nor 1, errs[1] when a
// counted row has no entry.
int kb_lk_probe(const uint32_t* table, uint32_t mask, KbLkFrag f, uint32_t one, uint32_t* counts, uint32_t* errs,
                int s);
// counts[i] <- counts[i] as a field element in Montgomery form (r2 = R^2 mod p).
int kb_lk_to_field(uint32_t* counts, uint64_t n, uint32_t r2, int s);

#ifdef __cplusplus
}
#endif

#endif

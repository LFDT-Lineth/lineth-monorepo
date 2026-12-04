// C API of kbd.cu: the opening's kernels (row gathers, the DEEP
// combination). Same conventions as kb.h.
#ifndef KB_GPU_D_H
#define KB_GPU_D_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// A DEEP column: a base codeword (one plane) or an extension codeword (six
// planes, planeStride words apart), weighted by alpha (a gnark E6).
typedef struct {
    const uint32_t* ptr;
    uint64_t planeStride;
    uint32_t isExt;
    uint32_t pad;
    uint32_t alpha[6];
} KbDeepCol;

// A DEEP claim point: rotation, base scale, combined claim.
typedef struct {
    uint32_t rot;
    uint32_t scale;
    uint32_t claim[6];
} KbDeepPoint;

// A column of a Lagrange evaluation: n base words, or n gnark E6 values
// (AoS, 6 words each).
typedef struct {
    const uint32_t* ptr;
    uint32_t isExt;
    uint32_t pad;
} KbEvalCol;

// A gnark E6 passed by value.
typedef struct {
    uint32_t w[6];
} KbE6;

int kb_denom_inv(uint32_t* dbi, uint32_t n, uint32_t gen, uint32_t one, KbE6 zeta, int s);
int kb_lagrange_weights(uint32_t* w, uint32_t n, uint32_t omega, uint32_t one, const uint32_t* z, int s);
int kb_inner_products(const KbEvalCol* cols, int ncols, const uint32_t* w, uint32_t n, uint32_t* partials, int bpc,
                      int s);
int kb_fold(const uint32_t* layer, uint32_t* next, uint32_t half, int logHalf, uint32_t genInv, uint32_t inv2,
            uint32_t one, const uint32_t* alpha, int s);
int kb_ext_leaves(const uint32_t* layer, uint32_t* leaves, uint32_t n, int s);
int kb_gather_rows(const uint32_t* code, uint64_t colStride, int ncols, const uint32_t* rows, int nrows, uint32_t* out,
                   int s);
int kb_prefix_product(uint32_t* x, uint64_t plane, uint32_t n, uint32_t* tot, uint32_t one, int s);
int kb_deep_combine(const KbDeepCol* cols, int ncols, uint32_t n, uint32_t* g, int s);
int kb_deep_points(const uint32_t* g, uint32_t n, int logn, const KbDeepPoint* pts, int npts, const uint32_t* dbi,
                   uint32_t* evals, const uint32_t* running, const uint32_t* alphaTop, int init, int s);

#ifdef __cplusplus
}
#endif

#endif

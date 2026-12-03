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

int kb_gather_rows(const uint32_t* code, uint64_t colStride, int ncols, const uint32_t* rows, int nrows, uint32_t* out,
                   int s);
int kb_deep_combine(const KbDeepCol* cols, int ncols, uint32_t n, uint32_t* g, int s);
int kb_deep_points(const uint32_t* g, uint32_t n, int logn, const KbDeepPoint* pts, int npts, const uint32_t* dbi,
                   uint32_t* evals, const uint32_t* running, const uint32_t* alphaTop, int init, int s);

#ifdef __cplusplus
}
#endif

#endif

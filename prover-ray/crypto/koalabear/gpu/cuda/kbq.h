// C API of kbq.cu, the global-quotient kernels. Same conventions as kb.h.
#ifndef KB_GPU_Q_H
#define KB_GPU_Q_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Program opcodes. 0..7 are base-field ops, 8..15 the same ops in the
// extension (op - 8), in vecprog's Op order.
enum {
    KB_ADD = 0, KB_SUB = 1, KB_MUL = 2, KB_DIV = 3,
    KB_DOUBLE = 4, KB_SQUARE = 5, KB_NEGATE = 6, KB_INVERSE = 7,
    KB_LIN_SET = 16, KB_LIN_MAC = 17, KB_ACC = 18,
    KB_STORE = 19, KB_ADDTO = 20, KB_CHECK = 21,
};

// A table leaf: the table of coset-major values (plane 0 of an extension
// table, the next planes planeStride words apart), read at offset.
typedef struct {
    const uint32_t* ptr;
    uint64_t planeStride;
    uint32_t offset;
    uint32_t pad;
} KbLeaf;

int kb_mul_table(uint32_t* dst, const uint32_t* src, uint64_t stride, int ncols, uint32_t n, const uint32_t* table, int s);
int kb_aos_to_planar(const uint32_t* src, uint32_t* dst, uint64_t planeStride, uint32_t n, int s);
int kb_planar_to_aos(const uint32_t* src, uint64_t planeStride, uint32_t* dst, uint32_t n, int s);
int kb_selector(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw, const uint32_t* num,
                uint32_t omegaP, int s);
int kb_cancellation(uint32_t* out, uint32_t n, uint32_t R, const uint32_t* shifts, const uint32_t* pw,
                    const uint32_t* roots, int nroots, int s);
int kb_combine_shares(const uint32_t* agg, uint64_t aggPlane, uint32_t* shares, uint64_t sharePlane, uint64_t shareStride,
                      uint32_t n, int ratio, const uint32_t* coefs, int s);
int kb_add_words(uint32_t* dst, const uint32_t* src, uint64_t count, int s);
int kb_program(const uint32_t* code, int ninstr, const uint32_t* consts, const KbLeaf* leaves, const uint64_t* cancels,
               int nbBase, int nbExt, uint32_t n, uint32_t ratio, uint64_t stride, const uint32_t* annInv,
               uint32_t* out, uint64_t outPlane, const uint64_t* outs, uint64_t outsPlane, uint32_t* flag, int s);
int kb_prefix_sum(uint32_t* x, uint64_t stride, int ncols, uint32_t n, uint32_t* totals, int s);
int kb_sub_ramp(uint32_t* z, uint64_t plane, uint32_t n, const uint32_t* c, uint32_t r2, int s);
int kb_e6_test(const uint32_t* a, const uint32_t* b, uint32_t* out, uint64_t count, int op, int s);

#ifdef __cplusplus
}
#endif

#endif

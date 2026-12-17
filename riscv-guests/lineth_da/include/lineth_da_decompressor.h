/*
 * lineth_da_decompressor: the blob decompressor of the RISC-V rollup guest, as a C library. It
 * turns the blobs of a DA stream back into the blocks of their conflations.
 *
 * Ownership
 *   - The caller owns every input. The library copies the dictionary of a decompressor and holds
 *     no pointer of the caller once a call returns.
 *   - The library owns what it returns, a lineth_da_decompressed, until the matching
 *     lineth_da_decompressed_free call. A *_free call accepts NULL and a result that holds
 *     nothing, and a result it frees is cleared.
 *   - A handle lives until lineth_da_decompressor_free, which accepts NULL.
 *
 * Errors
 *   Every call that can fail returns a status. A failure leaves its `out` cleared and writes a
 *   NUL-terminated message into `err`, cut to `err_cap` bytes; `err` may be NULL. A NULL pointer
 *   that the call needs, `out` included, is LINETH_DA_DECOMPRESSOR_ERR_INVALID_ARGUMENT.
 *
 * Trust
 *   Any input yields blocks or an error, and a call allocates the content of its frames within
 *   the limits of the decompressor. A result guarantees the format: each blob is
 *   the canonical packing of a payload, the chunk layout holds, the segments tile the range, every
 *   frame is in the DA form for the dictionary, and every payload is one RLP list of one or more
 *   RLP lists; the result is those items in order. The fields of each block, its transactions
 *   included, are bytes as the payload holds them, passed on unchecked. The caller checks the
 *   blobs against their KZG commitments and versioned hashes and takes both tails from a finalized
 *   rollup, whose proof attests that the blocks are the chain's truncated blocks
 *   [timestamp, blockHash, prevRandao, [transaction...], [from...]].
 *
 * Threads
 *   A decompressor is used by one thread at a time. Decompressors are independent of each other.
 *
 * Versions
 *   LINETH_DA_DECOMPRESSOR_ABI_VERSION is bumped on any change to the structs, the enum or the
 *   signatures, and lineth_da_decompressor_abi_version returns the one the library was built
 *   with. Statuses are appended, never reordered. The library reads the DA format of the rollup
 *   guest built from the same commit, so a release pairs with a rollup guest release.
 */
#ifndef LINETH_DA_DECOMPRESSOR_H
#define LINETH_DA_DECOMPRESSOR_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define LINETH_DA_DECOMPRESSOR_ABI_VERSION 1
#define LINETH_DA_DECOMPRESSOR_BLOB_BYTES  131072
/* The largest value of a limit: 2^48. */
#define LINETH_DA_DECOMPRESSOR_MAX_LIMIT   281474976710656ULL

/* Statuses are appended, never reordered: callers map them by value. */
typedef enum {
  LINETH_DA_DECOMPRESSOR_OK = 0,
  LINETH_DA_DECOMPRESSOR_ERR_INVALID_ARGUMENT,
  LINETH_DA_DECOMPRESSOR_ERR_INVALID_DICTIONARY,
  LINETH_DA_DECOMPRESSOR_ERR_INVALID_STREAM,
  LINETH_DA_DECOMPRESSOR_ERR_OUT_OF_MEMORY,
  LINETH_DA_DECOMPRESSOR_ERR_LIMIT_EXCEEDED,
} lineth_da_decompressor_status;

typedef struct lineth_da_decompressor lineth_da_decompressor;

/* The blocks of a decompress call, in order: block_count RLP lists, as the payloads hold them,
 * back to back in block_rlps, the block i taking block_rlp_lens[i] bytes. */
typedef struct {
  uint8_t *block_rlps;
  size_t block_rlps_len;
  size_t *block_rlp_lens;
  size_t block_count;
} lineth_da_decompressed;

/* The LINETH_DA_DECOMPRESSOR_ABI_VERSION the library was built with. */
uint32_t lineth_da_decompressor_abi_version(void);

/* Creates a decompressor over a zstd dictionary that declares an ID. A decompress call allocates
 * at most max_frame_content_bytes for the content of one frame and max_decompressed_bytes for the
 * content of all its frames, each from 1 to LINETH_DA_DECOMPRESSOR_MAX_LIMIT, else
 * INVALID_ARGUMENT. INVALID_DICTIONARY when the bytes are not such a dictionary. */
lineth_da_decompressor_status lineth_da_decompressor_new(const uint8_t *dictionary, size_t dictionary_len,
                                                         uint64_t max_frame_content_bytes,
                                                         uint64_t max_decompressed_bytes,
                                                         lineth_da_decompressor **out, char *err, size_t err_cap);
void                          lineth_da_decompressor_free(lineth_da_decompressor *decompressor);

/* Decompresses the segments that blob_count consecutive blobs of LINETH_DA_DECOMPRESSOR_BLOB_BYTES
 * each, back to back in blobs, carry into the blocks of their conflations, in order. The segments
 * start at the last parent_shared_blob_carry_over_tail_bytes of the first blob's payload, or at its
 * first byte for zero, and end final_shared_blob_carry_over_tail_bytes before the end of the stream
 * the blobs make; they tile that range exactly. The caller checks the blobs against their KZG
 * commitments and hashes. INVALID_ARGUMENT without blobs. INVALID_STREAM for a blob that is not the
 * canonical packing of a payload, a blob followed by another that holds less than a full payload, a
 * final tail that is not shorter than the bytes the last blob contributes to the range, a range
 * that segments do not tile, a segment that is not a frame the decoder accepts, or a frame that
 * decompresses to bytes other than one RLP list of one or more RLP lists, an empty conflation
 * included. LIMIT_EXCEEDED for a frame that declares more content than max_frame_content_bytes, or
 * frames that declare more in all than max_decompressed_bytes. The message names the blob or
 * segment, and the decoder's reason for a frame it rejects. */
lineth_da_decompressor_status lineth_da_decompress(lineth_da_decompressor *decompressor, const uint8_t *blobs,
                                                   size_t blob_count,
                                                   uint32_t parent_shared_blob_carry_over_tail_bytes,
                                                   uint32_t final_shared_blob_carry_over_tail_bytes,
                                                   lineth_da_decompressed *out, char *err, size_t err_cap);
void                          lineth_da_decompressed_free(lineth_da_decompressed *decompressed);

#ifdef __cplusplus
}
#endif

#endif /* LINETH_DA_DECOMPRESSOR_H */

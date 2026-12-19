# lineth_da

Data-availability building blocks for the RISC-V guests, packaged as the `lineth_da` Zig module. `src/root.zig` is the package module, one namespace per source file; guests consume the package as a path dependency.

The `zstd_decoder` namespace decompresses frames, the `encoding` namespace holds the byte formats of the DA stream, and the `decompress` namespace verifies a stream against the chunks that carry it. `encoding` and `decompress` hash and verify blob proofs through the `zkvm_calls` module of `lineth_zkvm_abi`, and `encoding` recovers transaction senders through zesu. A guest that uses `encoding` or `decompress` links the `zkvm_*` crypto providers of `lineth_accelerators` (`-Dzkvm-provide=true`), which supply sha256, keccak256, secp256k1 recovery and the verification of KZG blob proofs.

## `zstd_decoder`

Decompression of the DA frame against a dictionary, over upstream libzstd v1.5.6 (the unmodified release tarball pinned in `build.zig.zon`).

```zig
const decoder = try lineth_da.zstd_decoder.Decoder.init(allocator, lineth_da.dictionary_v2025_04_21);
defer decoder.deinit();
const checked = try decoder.validate(frame); // checks the header and extent of the frame once
try decoder.decompress(checked, out_buffer); // out_buffer.len is the content size the frame declares, `checked.content_size`
```

- **One frame form.** A DA frame has exactly one form: its header declares the content size, equal to the length of the payload (`out.len`), and the ID of the dictionary; it carries no content checksum; it is single-segment (RFC 8878 `Single_Segment_flag`), so its window is its content size, of at most `zstd_decoder.max_content_size` (2^27 + 1 bytes, libzstd's streaming-decoder default, so standard libzstd decoders decode the published data); it is complete and ends the input. `Decoder.validate` reads the header with `ZSTD_getFrameHeader`, checks these rules and returns a `Frame` that carries the declared `content_size`; `Decoder.decompress` takes that `Frame` and decodes it in one pass straight into `out` (`error.ContentSizeMismatch` unless `out.len` is the content size) with the dictionary.
- **Dictionary required.** `Decoder.init` takes the dictionary as runtime bytes and references them for the decoder's lifetime. Only a well-formed zstd dictionary that declares an ID is accepted. `lineth_da.dictionary_v2025_04_21` embeds `dictionaries/v2025-04-21.bin`; a host can pass bytes loaded from anywhere else.
- **Categorized errors.** `zstd_decoder.InitError` (`OutOfMemory`, `InvalidDictionary`) names why a decoder cannot be created; `zstd_decoder.FrameError` names why a frame is rejected: `TruncatedFrame` (the input ends early), `TrailingBytes` (bytes after the frame), `MalformedFrame` (not a zstd frame, a skippable frame, or corrupt content), `MissingContentSize`, `ContentSizeMismatch` (`decompress` only: the declared content size is not `out.len`), `MissingDictionaryId`, `DictionaryMismatch` (another dictionary's ID), `ChecksumPresent`, `WindowDescriptorPresent` (a window of its own instead of the content size) and `ContentTooLarge` (a content size beyond `max_content_size`).
- **Allocator.** libzstd allocates through `ZSTD_customMem` backed by the Zig allocator passed to `Decoder.init`: the decoder state and the dictionary when the decoder is created. Decompression allocates nothing, and a decoder is reusable across frames.

## `zstd_encoder`

`zstd_encoder.Encoder` compresses payloads into DA frames on the host: the module is built for native targets and its libzstd compressor sources are linked into native builds only.

```zig
const encoder = try zstd_encoder.Encoder.init(allocator, lineth_da.dictionary_v2025_04_21); // checks the dictionary
const frame = try encoder.compress(frame_allocator, payload); // the caller owns the frame
```

The settings are fixed: libzstd's highest level (22) with long-distance matching, in one pass, so the frame declares its content size, the dictionary ID in the header and no content checksum. At that level libzstd's window covers a payload of up to 2^27 bytes, so every frame is single-segment: its window is its content size, within the decoder's bound. `compress` checks the frame header for it and refuses a larger payload with `error.PayloadTooLarge`. The level costs compression time and memory, not decompression: libzstd's decoding work follows the sequences and literals of the frame, which the highest level makes fewer. `dictionary` has to be a well-formed zstd dictionary that declares an ID (`error.InvalidDictionary`, checked by `init` with an empty frame) and stays alive as long as the encoder, which, like the decoder, allocates through the Zig allocator it is given. `compress` creates its own libzstd context per call and loads the dictionary into it as a prefix, so libzstd sizes its tables for the level, the payload and the dictionary together; it only reads the dictionary, so any number of threads may compress with one encoder, over an allocator that serves them all.

### Builds

| Target | libzstd sources | C library |
| --- | --- | --- |
| freestanding rv64im (guest) | decoder only | none: `src/freestanding_c` supplies the two headers libzstd includes (`string.h`, `stdlib.h`); the `mem*` routines come from Zig's compiler runtime and libzstd's default allocation path reports exhaustion |
| native (tests) | decoder, and the single-threaded compressor behind `zstd_encoder` (`host/zstd_encoder.zig`) | the host libc |

The C declarations the package and the encoder use (types, constants, signatures) are translated from libzstd's own headers, `zstd.h` with `ZSTD_STATIC_LINKING_ONLY` and `zstd_errors.h`, once per target by `build.zig` and imported as `zstd_c`. The decoder and the encoder share the `ZSTD_customMem` hooks over a Zig allocator (`src/zstd_memory.zig`, imported as `zstd_memory`).

The decoder sources are compiled with `-ffunction-sections -fdata-sections`, so the linker keeps only what the guest calls, and with `-DZSTD_DISABLE_ASM`, so the portable decoder loops replace libzstd's x86-64 assembly on every target.

## `encoding`

Six parts, each its own file under `src/encoding/`.

**`truncation`** turns full Osaka or Amsterdam block RLPs into the blocks of the DA payload and serializes them.

```zig
const block = try encoding.truncation.truncateBlockRlp(output, scratch, block_rlp, chain_id);
const payload = try encoding.truncation.encodeBlocks(output, scratch, &.{block}); // the bytes a conflation's zstd frame decompresses to
const blocks = try encoding.truncation.payloadBlocks(output, payload); // the encodings of the blocks of the payload, in order
```

- A `TruncatedBlock` has the timestamp, the block hash (keccak256 of the header RLP), the parent hash, the prevRandao, the transactions without signature and chain ID, and the senders. The legacy form is `[nonce, gasPrice, gas, to, value, data]`; a typed transaction keeps its type byte and its field list without chain ID, yParity, r and s (an EIP-7702 authorization list keeps the signatures of its tuples).
- Senders are recovered with zesu's `recoverSender` and the `chain_id` argument, which is positive, under the rules every fork since Homestead shares: a signature's `s` is at most half the curve order (EIP-2). A legacy transaction's `v` is 27 or 28 (an unprotected signature) or 35 or 36 above twice the chain ID (an EIP-155 signature, which commits to the chain ID, the argument).
- The block is canonical RLP, `[header, transactions, ommers, withdrawals]`, with all the header fields of Osaka (21, ending with the requests hash) or of Amsterdam (23, which adds the block access list hash and the slot number), and ends with the block. The block's timestamp is a 64-bit integer; an ommer is a header whose timestamp is a 256-bit integer. The transactions are the ones the header's transactions root commits to: the trie over the wire form of the entries of the transaction list, key `RLP(index)`. A transaction is a legacy list or an access-list, fee-market or set-code envelope (types 1, 2 and 4), so a blob transaction (type 3) is rejected. The blocks are ones an l2-execution proof executed, so their transactions are valid Ethereum transactions and their fields are read as decoded. Every length an RLP item declares is checked against the bytes that remain before the item is decoded, to the depth of a transaction. Anything else is `error.MalformedBlock`; a sender that cannot be recovered, any other `v` of a legacy transaction, or a chain ID of zero is `error.SenderRecoveryFailed`; an allocator that refuses a request, in any step, is `error.OutOfMemory`.
- `payloadBlocks` takes a canonical payload, exactly one RLP list of lists, and returns the encodings of its items in order, each a slice of the payload; any other input is `error.MalformedPayload`.
- `truncateBlockRlp` and `encodeBlocks` allocate their result, and `payloadBlocks` its slice of slices, from `output`; `scratch` takes the decoded transactions and the encodings of the nested lists and can be reset between calls. Both are arenas: a rejection leaves its allocations behind.

**`segment`** is the form of a conflation's frame in the stream: `[4-byte big-endian nonzero length][zstd frame]`. `segment.next(&range)` returns the frame at the front of `range` and advances `range` past it; fewer than `segment.prefix_len` bytes are `error.MissingSegmentLength`, and a length that is zero or reaches past the end of `range` is `error.InvalidSegmentLength`. `segment.encode(allocator, frame)` allocates the segment of a frame, which is at most `segment.max_frame_len` bytes. `decompress`, the stream and the decompressor of the host layer read and write segments through it.

**`chunk_layout`** is the DA stream across its chunks. A `Joined` collects what each chunk contributes (`append` with its `Kind`, blob or calldata), in order; `joined.range(parent_tail, rejected_chunk)` is the range of the stream that starts at the last `parent_tail` bytes of the first chunk, or at its first byte for zero. A blob followed by another blob has to hold a full payload (`error.PartialBlobBeforeBlob`, with the blob's index written to `rejected_chunk`), and a positive tail needs a blob first chunk with a longer contribution (`error.InvalidParentCarryOverTail`). `Range.chunkLen(index)` is the bytes a chunk contributes to the range. `decompress` and the decompressor of the host layer share it.

**`blob_payload`** packs a payload, a 0xff terminal and zero padding into the 4096 elements of a blob, 254 bits per element (`pack`), and unpacks a blob back (`unpack`). A blob unpacks only when it is the canonical packing of its payload: every element is below 2^254 and the last nonzero byte of the stream is the terminal.

**`rolling_hash`** is the dataRollingHash fold, `keccak256(parent ‖ chunkHash)`, with the opening of the boundary preimage for a range that starts inside a chunk.

**`blob_kzg`** verifies EIP-4844 blob proofs without recomputing the commitment: the versioned hash of a commitment (`versionedHash`) and the proofs of a batch of blobs against their commitments (`verifyBatch`), by Constantine's `verify_blob_kzg_proof_batch` with the consensus specs' Fiat-Shamir batch weights, behind the `lineth_zkvm_kzg_verify_blob_batch` accelerator. The `zkvm_provide` providers define that accelerator and own the guest's one KZG context, which holds the embedded verification-only trusted setup. A blob element of at least the scalar field's order, an invalid commitment and an invalid proof do not verify; an empty batch verifies.

## `decompress`

`decompress.verifyDaChunks` verifies the DA stream of a rollup proof against the chunks that carry it. The stream is the segments `[4-byte big-endian nonzero length][zstd frame]`, one per conflation.

```zig
const verified = try lineth_da.decompress.verifyDaChunks(
    allocator, decoder, chunks, canonical_payloads,
    parent_data_rolling_hash, parent_shared_blob_carry_over_tail_bytes, parent_blob_data_rolling_hash,
);
```

- **Chunk binding.** A `Chunk` is the witness struct of the rollup input, declared with the `guest_common.ssz` views (`.bytes` of its byte lists, `.value` of `is_calldata`) so the decoded witness is the value verified. It is a blob (131072 physical bytes, a 48-byte commitment and a 48-byte proof, no calldata) or a calldata submission (no blob, commitment or proof). A blob is the canonical packing of its payload and the versioned hash of its commitment is the `chunk_hash`; calldata hashes to the `chunk_hash` with keccak256.
- **Layout.** The chunk payloads concatenate into the stream; a positive `parent_shared_blob_carry_over_tail_bytes` makes the first blob contribute only the last that many bytes of its payload. A blob followed by another blob holds a full payload (130047 bytes); a positive tail count needs a first blob with a longer payload; every chunk owns at least one byte inside the parsed segments; every calldata chunk ends at a segment boundary. `final_shared_blob_carry_over_tail_bytes` is the number of stream bytes after the last segment.
- **Segments.** One segment per entry of `canonical_payloads`: a nonzero length that stays inside the stream, then one frame in the DA form whose content size is the length of that payload and that decompresses with the decoder's dictionary to exactly those bytes.
- **dataRollingHash.** `end_data_rolling_hash` folds the chunk hashes onto `parent_data_rolling_hash`; a positive tail count starts the range inside the first chunk, which the parent hash includes, so `parent_blob_data_rolling_hash` has to open it.
- **KZG.** Once every chunk is bound, the blobs' EIP-4844 proofs are verified against the blobs and their commitments as one batch (`blob_kzg.verifyBatch`), in chunk order and before the layout is parsed: a blob is bound to its commitment, and so to the data L1 anchors.
- **Categorized errors.** `decompress.Error` names the rejection. Chunk binding: `NoChunks`, `MalformedChunk`, `NonCanonicalBlob`, `ChunkHashMismatch`, `BlobKzgMismatch`, `ParentBlobDataRollingHashMismatch`. Layout: `PartialBlobBeforeBlob`, `InvalidParentCarryOverTail`, `MissingSegmentLength`, `InvalidSegmentLength`, `ChunkOwnsNoBytes`, `CalldataEndsMidSegment`. Decompression: `InvalidFrame` (the segment is not one frame in the DA form for its payload: any `zstd_decoder.FrameError`), `PayloadMismatch` (the frame decodes to other bytes of the payload's length). And `OutOfMemory`.
- **Allocator.** The working buffers (the joined stream, one unpacked blob, the decompressed segment) are released before `verifyDaChunks` returns.

## Host libraries

The host layer is two shared libraries over the package, each with its own C header, ABI version and statuses, so a program that reads the DA stream loads the decompressor without the producer. A release pairs each library with a rollup guest built from the same commit; `lineth_da_abi_version` and `lineth_da_decompressor_abi_version` return the version of the C ABI the library was built with, which changes with the structs, the status enum or the signatures. `c_export/` is the module both libraries share: the `Report` of a call into the buffer of its caller, `bytesOf`, and the `std_options` of the libraries. Their C identifiers do not collide, so one program may include both headers.

### `lineth_da`

`host/` is the producer side of the DA format whose consumer side is `decompress`, declared in `include/lineth_da.h`: the conflation compressor and the DA stream a host runs ahead of the guests, with the same truncation, encoder, blob packing and hashes as the guests, so the blobs it seals are the ones `decompress.verifyDaChunks` accepts. `host/root.zig` is the module, one namespace per file.

```zig
const compress = try compressor.Compressor.init(allocator, dictionary, chain_id); // copies the dictionary
defer compress.deinit();
const frame = try compress.compress(block_rlps, null); // the caller owns the frame

var s = try stream.Stream.open(allocator, &.fresh(data_rolling_hash));
defer s.deinit();
const sealed = try s.append(frame, end_block); // the blobs this append sealed; `end_block` is the conflation's last block
defer stream.freeSealed(allocator, sealed);
```

- **`compressor`** truncates the full block RLPs of one conflation under the chain ID, encodes them as the canonical payload and compresses that into one frame. It decodes what it compresses; the numbers of the blocks, their links and the chain ID of their transactions are the caller's to check, and the caller labels the frame with the last block of the conflation when it appends it to a stream. It fails for no blocks, for a block that truncation cannot decode (`InvalidBlockRlp`, with the index of the block and `MalformedBlock` or `SenderRecoveryFailed` as the reason), for bytes that are not a zstd dictionary declaring an ID (`InvalidDictionary`) and for a refused allocation. Any number of threads may `compress` at once on one compressor: the dictionary is read-only and every call has its own arenas and libzstd context. The host layer builds zesu with its keccak memo, an unsynchronized global cache that only pays off inside a zkVM, compiled out.
- **`stream`** appends the segments of the conflations in order, packs them into blobs of 130047 payload bytes and seals each with its KZG commitment and proof, the versioned hash (`chunk_hash`) and the data rolling hash. A frame is opaque bytes of at least one byte, short enough for its length prefix. A blob is sealed lazily: a full blob stays open until the next segment needs room or `flush`. A sealed blob lists the cuts in it, each the end of a conflation's segment with the payload bytes that follow it (`unused_tail_bytes`). A stream opens at a `Position`, the end of the last proven rollup; inside a shared blob it checks that the blob is the canonical packing of a payload longer than the tail and folds from the parent hash to the data rolling hash, commits to it once, and requires the appended bytes to reproduce its tail (`SeededBlobMismatch`) before a `flush` is allowed. An append stages everything fallible before it changes the stream, so a failed append leaves the stream as it was. One thread at a time uses a stream; streams are independent.
- **`kzg_prover`** commits to blobs and proves them by Constantine's prover, called through the declarations that `lineth_accelerators` translates from Constantine's headers (`constantine_c`), over one embedded trusted-setup context, built on first use under a mutex and shared by every thread afterwards.
- **`c_api`** exports the functions of the header. A call returns a status, `OK` to `INTERNAL` in the order of `lineth_da_status`, and writes a NUL-terminated message into the buffer the call is given, cut to its size. Results are copied out: the library owns a `lineth_da_compressed` or `lineth_da_sealed_blobs` until its `_free` call, keeps no pointer of the caller past a call, and the handles of a compressor and a stream end with `lineth_da_compressor_free` and `lineth_da_stream_close`.

### `lineth_da_decompressor`

`decompressor/` turns the blobs of a DA stream back into the blocks of their conflations, declared in `include/lineth_da_decompressor.h`. It links the package alone, without the KZG prover, the encoder and the crypto providers of `lineth_da`, and exports the `lineth_da_decompress*` functions. `decompressor/root.zig` is the module.

```zig
var d = try decompressor.Decompressor.init(allocator, dictionary, .{
    .max_frame_content_bytes = 1 << 27,
    .max_decompressed_bytes = 1 << 30,
}); // copies the dictionary; each limit is from 1 to `decompressor.max_limit`, 2^48
defer d.deinit();
const blocks = try d.decompress(blobs, parent_tail, final_tail, null); // the blocks of the conflations the blobs carry; the caller owns them
```

- **`decompressor`** reads the segments that a range of blobs carries and returns the blocks of their conflations, in order, as the RLP lists the payloads hold (a payload the compressor made holds `[timestamp, …]`), back to back in `rlps`, the block `i` taking `lens[i]` bytes. It unpacks the blobs (`NonCanonicalBlob`), requires every blob but the last to hold a full payload (`PartialBlobBeforeBlob`) and concatenates the payloads into the stream. The range starts at the last `parent_shared_blob_carry_over_tail_bytes` bytes of the first blob's payload, which a positive tail shorter than that payload selects (`InvalidParentCarryOverTail`), and ends `final_shared_blob_carry_over_tail_bytes` bytes before the end of the stream, a tail shorter than the bytes the last blob contributes to the range (`InvalidFinalCarryOverTail`); the segments tile the range exactly (`MissingSegmentLength`, `InvalidSegmentLength`). A `Rejection` passed to `decompress` names the blob or segment of the errors that carry one, and the `zstd_decoder.FrameError` of `InvalidFrame`. Each frame is validated (`InvalidFrame` for any `zstd_decoder.FrameError`) and its declared content size checked against `Limits.max_frame_content_bytes` (`FrameLimitExceeded`) and, summed over the call, `Limits.max_decompressed_bytes` (`DecompressedLimitExceeded`) before a buffer of that size is allocated; the frame decompresses to one RLP list of one or more RLP lists (`InvalidPayload`, an empty conflation included), and `truncation.payloadBlocks` splits it into its blocks. Any input yields blocks or an error, and a call allocates the content of its frames within the limits. A result guarantees the format; the fields of each block are bytes as the payload holds them, passed on unchecked. The caller checks the blobs against their KZG commitments and versioned hashes and takes both tails from a finalized rollup, whose proof attests that the blocks are the chain's truncated blocks. It also fails for no blobs (`NoBlobs`), for bytes that are not a zstd dictionary declaring an ID (`InvalidDictionary`), for a limit outside 1 to `max_limit` (`InvalidLimits`) and for a refused allocation. One thread at a time uses a decompressor, whose libzstd context serves every frame.
- **`c_api`** exports the functions of the header. A call returns a status, `OK` to `LIMIT_EXCEEDED` in the order of `lineth_da_decompressor_status` (`INVALID_STREAM` for any rejection of `decompress` other than no blobs, which is `INVALID_ARGUMENT`, and the two limit errors, which are `LIMIT_EXCEEDED`; `lineth_da_decompressor_new` takes the two limits and answers `INVALID_ARGUMENT` for one outside 1 to `LINETH_DA_DECOMPRESSOR_MAX_LIMIT`), and writes a NUL-terminated message into the buffer the call is given, cut to its size. The library owns a `lineth_da_decompressed` (the blocks as `block_rlps`, `block_rlp_lens` and `block_count`) until `lineth_da_decompressed_free`, keeps no pointer of the caller past a call, and the handle of a decompressor ends with `lineth_da_decompressor_free`.

### Builds

`make host-lib` builds `zig-out/lib/liblineth_da.so` and `liblineth_da_decompressor.so` (`.dylib` on macOS) and installs `zig-out/include/lineth_da.h` and `lineth_da_decompressor.h`: `safe` mode, stripped, for the machine that builds them, with a baseline CPU model, so the libraries do not depend on the CPU features of the machine, and on Linux glibc 2.39. libzstd is compiled with hidden visibility, and on Linux lld applies a version script, `host/lineth_da.map` or `decompressor/lineth_da_decompressor.map`, which exports the library's own functions and nothing else (`lineth_da_*` and `lineth_da_decompress*`). Zig links a Mach-O library without an export list, so the `lineth_da` dylib also exports the `zkvm_*` providers and the Nim runtime symbols of the Constantine archive; the `lineth_da_decompressor` dylib exports its functions and the two symbols of the linker. The Constantine archive is built by the host's Nim and clang, so a Linux `lineth_da` needs the glibc of the machine that built it: the release builds on Ubuntu 24.04.

| Make target | Result |
| --- | --- |
| `host-lib` | the libraries and the headers |
| `host-lib-check` | on Linux, fails unless `nm -D` lists each library's own functions alone (`lineth_da_*` and `lineth_da_decompress*`), and the newest `GLIBC_x.y` of `objdump -T` is at most 2.39; on macOS, fails when `nm -gU` lists libzstd symbols, or symbols other than its functions and the linker's for the decompressor; elsewhere skipped |
| `host-lib-asset RELEASE_VERSION=<semver> RELEASE_DIR=<dir>` | builds the libraries and writes them as `lineth_da_v<version>_<os>_<arch>.<so\|dylib>` and `lineth_da_decompressor_v<version>_<os>_<arch>.<so\|dylib>` into `RELEASE_DIR`, where `<os>_<arch>` is `linux_x86_64`, `linux_arm64` or `darwin_arm64` |
| `host-lib-bundle RELEASE_VERSION=<semver> RELEASE_DIR=<dir> [LICENSE_DIR=<dir>]` | fails unless both libraries of the three platforms are in `RELEASE_DIR`, and writes one archive per library: `lineth-da-libs-v<version>.zip` with the `lineth_da` libraries and `lineth-da-decompressor-libs-v<version>.zip` with the `lineth_da_decompressor` libraries, each with the dictionaries of `dictionaries/` and the licenses |

The release workflow attaches both archives to the `riscv-lineth-da` release, so a consumer downloads the archive of the library it loads.

## Dictionary

`dictionaries/v2025-04-21.bin` is the zstd dictionary (64 KiB, zstd dictionary format) the guests embed and the libraries compress and decompress with. The release archives carry every file of `dictionaries/`.

## Development

```bash
make -C lineth_da test      # native unit tests, and the shared libraries of the host layer built and checked
make -C lineth_da host-lib  # the shared libraries of the host layer
```

The native tests are built with `-Dhost-tools=true`, which `make test` passes: the tests read the official EIP-4844 reference vectors (`tests/` of c-kzg-4844 v2.1.5, a lazy dependency), compute blob commitments and proofs with Constantine's KZG prover, truncate every valid block of the Ethereum Foundation's zkevm fixtures (`tests-zkevm@v21.0.5`, the shared fixtures directory that `make test` passes as `-Dzkevm-fixtures`) and compare the result with the hash, parent hash, prevRandao, timestamp, senders and stripped transactions the fixtures list, and each case's encoded payload with the specified layout built from the same facts; edit the bytes of selected fixture blocks one place at a time and check what `truncation` rejects; compress, decompress and verify the canonical payloads of a fixed selection of fixture blocks in the suites of `test/reference/` (which run when `-Dzkevm-fixtures` is given and are skipped, with a warning, otherwise), and link the host build of the crypto providers, which builds the Constantine archive with the full trusted setup embedded. The selection (`test/support/ef_conflations.zig`) names every block by fixture file, case and position, so each machine reads the same blocks: a legacy, an access-list, a fee-market and a set-code transaction, a block with 32 KiB of calldata, one with twenty transactions, an empty block, a block whose access list has 1397 entries, a block of 257 KiB and a block with a blob transaction; `test/reference/ef_selection_test.zig` checks that the blocks have what they are picked for. A package that depends on `lineth_da` builds the guest side only, unless it passes `-Dhost-tools=true`, which also exposes the modules the tests of a consumer build real DA streams with: `support` (the byte-level pieces of a DA stream and the blob commitments and proofs of Constantine), `zstd_encoder` (the package's frame encoder) and `ef_blocks` (the cases of the EF zkevm fixtures with the facts the fixtures list for the blocks they accept, hex-decoded). The three are compiled at the `-Doptimize` the consumer passes. `test/host/` tests the `lineth_da` library, one subject per file: the compressor, the stream and its resumes, the guest's acceptance of what the host emits, the C ABI against its header, threads, and the KZG prover against the reference vectors. `test/decompressor/` tests the decompressor: every range of conflations a rollup can hold, decompressed from the blobs of a stream, the rejections of malformed blobs, the C ABI against its header, and that both headers translate in one unit. The tests that need real blocks take them from the selection and are skipped without `-Dzkevm-fixtures`; the others, which feed the stream synthetic frames and random payloads, run without it. `test/reference/` checks the package against the facts of the EF corpus.

// Package gpu holds an experimental CUDA backend for the KoalaBear FRI
// commit: Reed-Solomon encoding (rate 2) and Poseidon2 Merkle hashing,
// bit-identical to [fri.Commit].
//
// All of it is behind the `gpu` build tag; without the tag this package is
// empty and needs no CUDA. Build the library first with `make` in this
// folder, see the Makefile.
package gpu

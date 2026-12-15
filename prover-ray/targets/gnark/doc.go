// Package gnark sets up, stores and proves the BLS12-381 PLONK wrapper of a
// wiop proof ([wiop.WrapperCircuit]): the proof of an aggregation job goes to
// L1, where it is verified with the EIP-2537 BLS12-381 precompiles.
//
// [Compile] compiles the wrapper of a system; [Setup] runs the PLONK setup of
// the compiled wrapper on a caller-supplied KZG SRS ([LoadSRS] reads one from
// disk, sized for the compiled wrapper). [Wrapper.WriteAssets]
// stores the compiled circuit, the proving key, the verifying key and the
// Solidity verifier in one directory; [LoadAssets] reads the circuit and the
// proving key back. [Wrapper.Prove] proves a wiop proof and verifies the
// result before returning it; [EncodeSolidity] writes it in the layout the
// Solidity verifier reads.
//
// The public inputs are those of [wiop.WrapperCircuit]: the packed guest output,
// then the packed program VK.
package gnark

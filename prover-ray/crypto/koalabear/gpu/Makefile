# Builds the CUDA library that the `gpu` build tag links against:
#
#	make -C prover-ray/crypto/koalabear/gpu
#	go test -tags gpu ./crypto/koalabear/gpu/...
#
# CUDA_ARCH defaults to sm_89 (L4, L40S); use sm_120 for an RTX 5090.
NVCC      ?= nvcc
CUDA_ARCH ?= sm_89

cuda/build/libkbgpu.a: cuda/kb.cu cuda/kb.h
	mkdir -p cuda/build
	$(NVCC) -O3 -arch=$(CUDA_ARCH) -Xcompiler -fPIC -c cuda/kb.cu -o cuda/build/kb.o
	ar rcs $@ cuda/build/kb.o

clean:
	rm -rf cuda/build
.PHONY: clean

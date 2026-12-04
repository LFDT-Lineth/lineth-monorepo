# Builds the CUDA library that the `gpu` build tag links against:
#
#	make -C prover-ray/crypto/koalabear/gpu
#	go test -tags gpu ./crypto/koalabear/gpu/...
#
# CUDA_ARCH defaults to sm_89 (L4, L40S); use sm_120 for an RTX 5090.
NVCC      ?= nvcc
CUDA_ARCH ?= sm_89
FLAGS      = -O3 -arch=$(CUDA_ARCH) -Xcompiler -fPIC

cuda/build/libkbgpu.a: cuda/build/kb.o cuda/build/kbq.o cuda/build/kbd.o cuda/build/kbm.o
	ar rcs $@ $^

cuda/build/%.o: cuda/%.cu cuda/kb.h cuda/kbq.h cuda/kbd.h cuda/kbm.h cuda/kb_field.cuh
	mkdir -p cuda/build
	$(NVCC) $(FLAGS) -c $< -o $@

clean:
	rm -rf cuda/build
.PHONY: clean

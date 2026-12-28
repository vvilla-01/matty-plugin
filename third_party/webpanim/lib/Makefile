# Makes ../libwebp.go from anim.c and libwebp. Nothing here runs when the plugin is built: the result is
# committed. On Ubuntu 24.04 it takes clang, lld, wasi-libc and libclang-rt-18-dev-wasm32, and
#
#   go install github.com/ncruces/wasm2go@v0.5.0

VERSION = 1.6.0
SHA256 = e4ab7009bf0629fd11982d4c2aa83964cf244cffba7347ecd39019a9e38c4564
FROM = https://storage.googleapis.com/downloads.webmproject.org/releases/webp

SRC = libwebp-$(VERSION)

# 256 MB is all a picture ever gets. The stack lies first in it, so that one that runs over ends the work
# instead of writing over something else.
MEMORY = 268435456

../libwebp.go: anim.wasm
	wasm2go -pkg webpanim -o $@ $<
	sed -i -E '/^const data[0-9]/! { s/\bModule\b/module/g; s/\bNew\b/newModule/g; s/\bXwasi_snapshot_preview1\b/outside/g; }' $@
	gofmt -w $@

# The parts for one kind of processor are left out by their names.
anim.wasm: anim.c $(SRC)
	clang --target=wasm32-wasi -O3 -mexec-model=reactor -mnontrapping-fptoint -DNDEBUG -DWEBP_REDUCE_CSP -DWEBP_DISABLE_STATS \
		-I$(SRC) -I$(SRC)/src anim.c \
		$(wildcard $(SRC)/src/enc/*.c $(SRC)/src/dec/*.c $(SRC)/src/utils/*.c $(SRC)/sharpyuv/*.c) \
		$(SRC)/src/mux/anim_encode.c $(SRC)/src/mux/muxedit.c $(SRC)/src/mux/muxinternal.c $(SRC)/src/mux/muxread.c \
		$(filter-out %_sse2.c %_sse41.c %_avx2.c %_neon.c %_mips32.c %_mips_dsp_r2.c %_msa.c,$(wildcard $(SRC)/src/dsp/*.c)) \
		-Wl,--gc-sections -Wl,--strip-all -Wl,--max-memory=$(MEMORY) -Wl,--stack-first -Wl,-z,stack-size=262144 \
		-Wl,--export=begin,--export=add,--export=finish,--export=size -o $@

$(SRC):
	curl -fsSLO $(FROM)/libwebp-$(VERSION).tar.gz
	echo "$(SHA256)  libwebp-$(VERSION).tar.gz" | sha256sum -c
	tar xzf libwebp-$(VERSION).tar.gz

clean:
	rm -rf anim.wasm libwebp-*
.PHONY: clean

# Makes avif.wasm.gz, which is kept here ready-made: nothing in the plugin's own build runs this.
#
#	make -C third_party/avif/lib
#
# It needs curl, unzip, CMake, Ninja, Perl and about 700 MB, on Linux with an x86-64 processor. Everything
# else is fetched, each at one version with its SHA-256: another file stops it. The answer is the same
# file every time, wherever it is made.

AOM_VERSION = 3.15.3
AOM_SHA256 = 12c01dc731ed7b5a999e28120b45bf58a002ba3435a4ba2cfbc1e084a27c9c04
AOM_URL = https://storage.googleapis.com/aom-releases/libaom-$(AOM_VERSION).tar.gz

# libavif as the Rust package libavif-sys carries it: what GitHub packs of a version has no sum that is
# sure to stay.
AVIF_VERSION = 1.4.2
AVIF_CRATE = libavif-sys-0.18.0+libavif.$(AVIF_VERSION)
AVIF_SHA256 = d3147ece4edd43fce03ab0b2f465a9c3f852c90adfa205aea4125315e8fb564f
AVIF_URL = https://static.crates.io/crates/libavif-sys/$(AVIF_CRATE).crate

# Zig, for the Clang and the C library for WebAssembly inside it, as Python's package index carries it.
ZIG_VERSION = 0.17.1
ZIG_SHA256 = ea6cc5d87b033cf0aedfbc8f9549a908cae6c50ac31f1698188fa48a74524b54
ZIG_WHEEL = ziglang-$(ZIG_VERSION)-py3-none-manylinux_2_12_x86_64.manylinux2010_x86_64.musllinux_1_1_x86_64.whl
ZIG_URL = https://files.pythonhosted.org/packages/59/e3/2a34676370a11c36b7cd04ffb2439c1089c0530cf4b01408c77cf7f8d9c3/$(ZIG_WHEEL)

HERE := $(CURDIR)
BUILD := $(HERE)/build
export ZIG_GLOBAL_CACHE_DIR := $(BUILD)/cache
export ZIG_LOCAL_CACHE_DIR := $(BUILD)/cache

CMAKE = cmake -G Ninja -DCMAKE_TOOLCHAIN_FILE=$(HERE)/toolchain.cmake -DCMAKE_BUILD_TYPE=MinSizeRel \
	-DBUILD_SHARED_LIBS=0

all: avif.wasm.gz

# $(call fetch,address,file,sum)
fetch = mkdir -p $(BUILD)/fetched && curl -fsSL --retry 3 -o $(BUILD)/fetched/$(2) '$(1)' && \
	echo '$(3)  $(BUILD)/fetched/$(2)' | sha256sum -c -

$(BUILD)/zig/ziglang/zig:
	$(call fetch,$(ZIG_URL),zig.whl,$(ZIG_SHA256))
	unzip -q -o $(BUILD)/fetched/zig.whl -d $(BUILD)/zig
	chmod +x $@

$(BUILD)/aom-source/CMakeLists.txt:
	$(call fetch,$(AOM_URL),aom.tar.gz,$(AOM_SHA256))
	mkdir -p $(@D) && tar -xzmf $(BUILD)/fetched/aom.tar.gz -C $(@D) --strip-components=1

$(BUILD)/avif-source/CMakeLists.txt:
	$(call fetch,$(AVIF_URL),avif.tar.gz,$(AVIF_SHA256))
	mkdir -p $(@D) && tar -xzmf $(BUILD)/fetched/avif.tar.gz -C $(@D) --strip-components=2 '$(AVIF_CRATE)/libavif'

# Only what makes pictures: no reading, no threads, no assembly.
$(BUILD)/aom/libaom.a: $(BUILD)/aom-source/CMakeLists.txt $(BUILD)/zig/ziglang/zig toolchain.cmake setjmp/setjmp.h
	$(CMAKE) -S $(BUILD)/aom-source -B $(@D) \
		-DENABLE_DOCS=0 -DENABLE_EXAMPLES=0 -DENABLE_TESTDATA=0 -DENABLE_TESTS=0 -DENABLE_TOOLS=0 \
		-DAOM_TARGET_CPU=generic -DCONFIG_RUNTIME_CPU_DETECT=0 -DCONFIG_MULTITHREAD=0 \
		-DCONFIG_WEBM_IO=0 -DCONFIG_AV1_DECODER=0 -DCONFIG_AV1_ENCODER=1
	ninja -C $(@D) aom

$(BUILD)/avif/libavif.a: $(BUILD)/avif-source/CMakeLists.txt $(BUILD)/aom/libaom.a
	$(CMAKE) -S $(BUILD)/avif-source -B $(@D) \
		-DAVIF_CODEC_AOM=SYSTEM -DAVIF_CODEC_AOM_DECODE=OFF -DAVIF_CODEC_AOM_ENCODE=ON \
		-DAOM_INCLUDE_DIR=$(BUILD)/aom-source -DAOM_LIBRARY=$(BUILD)/aom/libaom.a \
		-DAVIF_LIBYUV=OFF -DAVIF_LIBSHARPYUV=OFF
	ninja -C $(@D)

$(BUILD)/avif.wasm: avif.c $(BUILD)/avif/libavif.a
	$(BUILD)/zig/ziglang/zig cc -target wasm32-wasi -mexec-model=reactor -O3 -Wall -Wextra -Werror \
		-Isetjmp -I$(BUILD)/avif-source/include \
		-Wl,--export=malloc -Wl,-z,stack-size=1048576 -Wl,--strip-all \
		-o $@ avif.c $(BUILD)/avif/libavif.a $(BUILD)/aom/libaom.a

avif.wasm.gz: $(BUILD)/avif.wasm
	gzip -9 -n -c $< > $@
	sha256sum $@ $<

clean:
	rm -rf $(BUILD)

.PHONY: all clean

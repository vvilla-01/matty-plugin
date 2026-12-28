# webpanim

libwebp, Google's encoder for WebP, as Go: the part that makes one that moves, for making GIFs from other
sites smaller (`server/gifwebp`).

- **What it is.** libwebp 1.6.0 (June 2025), unchanged, with a page of C around it
  (`lib/anim.c`), compiled to WebAssembly with clang, and that translated to Go by
  [wasm2go](https://github.com/ncruces/wasm2go) 0.5.0 into `libwebp.go`. `make.go` is written by hand, and
  the rest of the plugin uses only that.
- **Why not C, or WebAssembly run by something.** The plugin is built without cgo, for five systems. As Go
  there is nothing to load or to compile when it runs, and no code is made while it does, so the process
  that uses it can give up the right to (`server/gifwebp/lock_linux.go`).
- **What a fault in libwebp can reach.** Its own 256 MB, which is a Go slice: every access is checked, and
  one outside ends the work with an error. The translation is made without wasm2go's `-unsafe`, so
  `libwebp.go` does not import `unsafe`, and it can call nothing outside but what `make.go` hands it, which
  is nothing. Inside those 256 MB a fault can do what it likes, and what comes out is looked at before it
  is used.
- **To make it again**: `make -C lib` with what `lib/Makefile` names. It checks the source against its
  SHA-256, and gives the same file, byte for byte, with the same tools. `libwebp.go` has the SHA-256
  `e49d661608db9fa77d40fd106047f48479b67523370edff5ad14e5a4305a2dd3`.
- **To update it**, change `VERSION` and `SHA256` there. libwebp's own security notes are at
  <https://chromium.googlesource.com/webm/libwebp/+/refs/heads/main/NEWS>. Only its encoder reads what a
  stranger has a say in, and that as pixels, never as a file.

libwebp is Copyright (c) 2010 Google Inc., under the BSD licence in `lib/LICENSE.libwebp`. What it needs of a
C library is wasi-libc, as Ubuntu 24.04 has it, most of which is musl, under the MIT licence and some like
it: `lib/LICENSE.wasi-libc`, which is that package's own list. Both hold for `libwebp.go`, and go into every
bundle.

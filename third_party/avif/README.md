# avif, the part that makes pictures

The library the server makes AVIF copies with, while an admin has the switch **Try AVIF for pictures (test)** on,
and never otherwise. Inside it are [libavif](https://github.com/AOMediaCodec/libavif) 1.4.2 and
[libaom](https://aomedia.googlesource.com/aom/) 3.15.3, under their own licences (`lib/LICENSE.libavif`,
`lib/LICENSE.aom`). They are compiled to WebAssembly here, and [wazero](https://github.com/tetratelabs/wazero)
runs that in its sandbox: no C, nothing to install, no files, no network and no way out of its own memory.

It began as [github.com/gen2brain/avif](https://github.com/gen2brain/avif) v0.6.0, under the MIT licence
(`LICENSE`), and keeps that name. Its author stopped in November 2026, with libaom at 3.14.1, so what is inside
is built and kept up to date here. The plugin's `go.mod` points at this copy with a `replace`.

`make check-server` vets this copy and runs its tests.

## What is here

- `lib/avif.wasm.gz` is made by `lib/Makefile` from `lib/avif.c`, libavif and libaom; what the C library adds
  is under `lib/LICENSE.runtime`. Its SHA-256 is `f3e078a998e0f3dd43b02685c17857f1671d230324020694174760dcead73dfe`,
  and unpacked `607cd1e051821dc59e1c566cdf0673008b6488d33c30af665cd8649066c0ccba`. Anyone who runs the Makefile
  gets the same. It can only make a still picture: reading one, and with it dav1d, and animations are not in it.
  Where libaom finds a fault in what it was given, or has no memory left, the picture ends there with an error
  (`longjmp` in `lib/avif.c`).
- `make.go` is the Go side. It makes one still picture and hands back its bytes, in memory that is
  given back afterwards and is at most 512 MB, for no longer than its caller waits. A picture it fails at is an
  error, and so is an encoder that cannot run at full speed: on a machine that lets no program run code of its own,
  or a processor without SSE4.1 (x86) or the ARMv8.1 atomics, wazero would otherwise read it step by step, about
  fifteen times slower.
- Left out of the original: loading a libavif installed on the machine, which it did first unless every single
  build was made with the `nodynamic` tag; stopping the whole program when the machine lets it run no code of its
  own; and its other form, 16 MB of Go.

## A newer libavif or libaom

Put its version and SHA-256 into `lib/Makefile`, run `make -C third_party/avif/lib`, write the versions and the
two sums it prints here, and run `make check-server`. libaom's releases are at
<https://storage.googleapis.com/aom-releases/>.

If AVIF turns out not to be worth it, this folder, `server/pictures_avif.go` and the setting go together.

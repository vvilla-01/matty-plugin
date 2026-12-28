# avif, the part that makes pictures

The library the server makes AVIF copies with, while an admin has the switch **Try AVIF for pictures (test)** on,
and never otherwise. It is [github.com/gen2brain/avif](https://github.com/gen2brain/avif) at v0.6.0, under the MIT
licence (`LICENSE`), and inside it [libavif](https://github.com/AOMediaCodec/libavif) and
[libaom](https://aomedia.googlesource.com/aom/), under their own (`lib/LICENSE.libavif`, `lib/LICENSE.aom`).
They were compiled to WebAssembly, and [wazero](https://github.com/tetratelabs/wazero) runs that in its sandbox:
no C, nothing to install, no files, no network and no way out of its own memory.

The plugin's `go.mod` points at this copy with a `replace`. A copy, because the original first looks for a
libavif installed on the machine and loads that instead, unless every single build is made with the `nodynamic`
tag; because it stops the whole program when the machine lets it run no code of its own; and because its other
form, 16 MB of Go, is left out.

`make check-server` vets this copy and runs its tests.

## What is here, and what is changed

- `lib/avif.wasm.gz` is the original's, byte for byte: made by its `lib/Makefile` from `lib/avif.c`, both kept here
  to say how. Its SHA-256 is `92ffd604d276359c2df829effc615cd9f286c36ece5761644929e4396eb97360`, and unpacked
  `52181752f8d92a43dfd0ca33179d32fdf7452a669cc1e260f37fabb8319de6bf`.
- `make.go` takes the place of the rest. It makes one still picture and hands back its bytes, in memory that is
  given back afterwards and is at most 512 MB, for no longer than its caller waits. A picture it fails at is an
  error, and so is an encoder that cannot run at full speed: on a machine that lets no program run code of its own,
  or a processor without SSE4.1 (x86) or the ARMv8.1 atomics, wazero would otherwise read it step by step, about
  fifteen times slower.
- Left out: loading an installed library, reading AVIF, animations, orientation.

If AVIF turns out not to be worth it, this folder, `server/pictures_avif.go` and the setting go together.

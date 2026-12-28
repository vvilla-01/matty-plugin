# webp, the part that makes pictures

The Go library the server makes WebP pictures with. It is
[github.com/gen2brain/webp](https://github.com/gen2brain/webp) at v0.6.4, under the MIT licence (`LICENSE`),
and inside it Google's [libwebp](https://github.com/webmproject/libwebp) 1.6.0, under its own
(`lib/LICENSE.libwebp`). libwebp was compiled to WebAssembly and that translated to Go, so it is plain
Go to the compiler: no C, nothing to install, and no way out of its own memory.

The plugin's `go.mod` points at this copy with a `replace`. A copy, because the original first looks for a
libwebp installed on the machine and loads that instead, unless every single build is made with the
`nodynamic` tag, and because its loader makes the plugin a dynamically linked program, which does not start
on every Linux.

`make check-server` vets this copy and runs its tests.

## What is here, and what is changed

- `libwebp.go` is the original's, byte for byte: made by its `lib/Makefile` from `lib/webp.c`, both kept here
  to say how. Its SHA-256 is `854dffeb8d261bc0c7925510f3a375beb986e9ad6319c34394168f0e9156fa18`.
- `encode.go` takes the place of the rest. It makes one still picture and hands back its bytes. A part of a
  larger picture is packed first, which the original got wrong, and a picture the encoder has no memory
  for is an error.
- Left out: loading an installed library, reading WebP (the server reads it with
  `golang.org/x/image/webp`), animations, orientation, and the WebAssembly file itself.

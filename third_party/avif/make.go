// Package avif makes AVIF pictures with libavif and libaom, compiled to WebAssembly and run in the
// program's own sandbox for it (wazero), so that nothing outside the program is needed or loaded.
//
// It is a part of github.com/gen2brain/avif; README.md says which, and what is changed.
package avif

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"golang.org/x/sys/cpu"
)

//go:embed lib/avif.wasm.gz
var compressed []byte

const (
	// The most memory one picture may take, in the 64 KB pages WebAssembly counts in. A picture of
	// 640 × 360 takes about a tenth of it.
	maxPages = 512 << 20 >> 16

	// The largest side a picture may have here.
	maxSide = 4096

	// Half the colour of the brightness each way, as every JPEG and WebP of ours has.
	chroma420 = 3
)

// ErrEncode is a picture the encoder made nothing of.
var ErrEncode = errors.New("avif: the encoder made nothing")

// Maker is an encoder ready for use, about 15 MB of it. It makes one picture at a time or several,
// each in memory of its own that goes with it.
type Maker struct {
	runtime wazero.Runtime
	module  wazero.CompiledModule
}

// New is an encoder, which takes a few seconds of work. Where the machine does not let a program write
// code of its own and run it, or its processor lacks what that code is made with, there is none, and
// that is an error: read step by step instead, which is what wazero does there unless told not to, the
// encoder keeps a processor busy for half a minute with one small picture.
func New(ctx context.Context) (maker *Maker, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			maker, err = nil, fmt.Errorf("avif: %v", fault)
		}
	}()

	// What wazero looks for itself, but not when it is told to compile.
	if !cpu.X86.HasSSE41 && !cpu.ARM64.HasATOMICS {
		return nil, errors.New("avif: not on this processor")
	}

	unpacked, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	code, err := io.ReadAll(unpacked)
	if err != nil {
		return nil, err
	}

	// A call ends when its context does, so that no picture can take for ever.
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler().
		WithCoreFeatures(api.CoreFeaturesV2|experimental.CoreFeaturesThreads).
		WithMemoryLimitPages(maxPages).
		WithCloseOnContextDone(true))

	module, err := runtime.CompileModule(ctx, code)
	if err == nil {
		_, err = wasi_snapshot_preview1.Instantiate(ctx, runtime)
	}
	if err != nil {
		_ = runtime.Close(ctx)
		return nil, err
	}

	return &Maker{runtime: runtime, module: module}, nil
}

// Close lets go of the encoder's memory. No picture may be under way.
func (m *Maker) Close(ctx context.Context) error {
	return m.runtime.Close(ctx)
}

// Make is a picture as an AVIF, laid on black where it can be seen through. Quality is 1 to 100, and
// speed 0, the slowest and smallest, to 10.
func (m *Maker) Make(ctx context.Context, picture image.Image, quality, speed int) (_ []byte, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			err = fmt.Errorf("avif: %v", fault)
		}
	}()

	bounds := picture.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 || width > maxSide || height > maxSide {
		return nil, fmt.Errorf("avif: a picture of %d × %d", width, height)
	}
	pixels := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(pixels, pixels.Rect, image.Black, image.Point{}, draw.Src)
	draw.Draw(pixels, pixels.Rect, picture, bounds.Min, draw.Over)

	// No files, no clock and nowhere to write: only its own memory.
	instance, err := m.runtime.InstantiateModule(ctx, m.module, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, err
	}
	defer instance.Close(context.WithoutCancel(ctx))

	reserve := func(size int) (uint32, error) {
		answer, err := instance.ExportedFunction("malloc").Call(ctx, uint64(size))
		if err != nil {
			return 0, err
		}
		if answer[0] == 0 {
			return 0, ErrEncode
		}

		return uint32(answer[0]), nil
	}

	in, err := reserve(len(pixels.Pix))
	if err != nil {
		return nil, err
	}
	size, err := reserve(8)
	if err != nil {
		return nil, err
	}
	memory := instance.Memory()
	if !memory.Write(in, pixels.Pix) || !memory.WriteUint64Le(size, 0) {
		return nil, ErrEncode
	}

	quality, speed = min(max(quality, 1), 100), min(max(speed, 0), 10)
	answer, err := instance.ExportedFunction("encode").Call(ctx, uint64(in), uint64(width), uint64(height),
		uint64(size), uint64(quality), uint64(quality), uint64(speed), chroma420, 0)
	if err != nil {
		return nil, err
	}

	length, ok := memory.ReadUint32Le(size)
	if !ok || length == 0 || answer[0] == 0 {
		return nil, ErrEncode
	}
	data, ok := memory.Read(uint32(answer[0]), length)
	if !ok {
		return nil, ErrEncode
	}

	// The memory goes with the instance; the picture is a copy.
	return bytes.Clone(data), nil
}

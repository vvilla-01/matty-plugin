#include <setjmp.h>
#include <stddef.h>
#include <stdint.h>

#include "avif/avif.h"

// encode makes one still picture out of width × height pixels of red, green, blue and see-through, and
// answers with its bytes and, at size, how many. Nothing, when it cannot. What it reserves is not given
// back: the memory of this module goes with the picture (make.go).
__attribute__((export_name("encode")))
uint8_t *encode(uint8_t *pixels, int width, int height, uint32_t *size, int quality, int speed) {
    avifImage *image = avifImageCreate(width, height, 8, AVIF_PIXEL_FORMAT_YUV420);
    avifEncoder *encoder = avifEncoderCreate();
    if (!image || !encoder) {
        return NULL;
    }

    avifRGBImage rgb;
    avifRGBImageSetDefaults(&rgb, image);
    rgb.maxThreads = 1;
    rgb.alphaPremultiplied = 1;
    rgb.pixels = pixels;
    rgb.rowBytes = (uint32_t)width * 4;

    encoder->maxThreads = 1;
    encoder->quality = quality;
    encoder->qualityAlpha = quality;
    encoder->speed = speed;

    avifRWData output = AVIF_DATA_EMPTY;
    if (avifImageRGBToYUV(image, &rgb) != AVIF_RESULT_OK ||
        avifEncoderAddImage(encoder, image, 1, AVIF_ADD_IMAGE_FLAG_SINGLE) != AVIF_RESULT_OK ||
        avifEncoderFinish(encoder, &output) != AVIF_RESULT_OK) {
        return NULL;
    }

    *size = (uint32_t)output.size;
    return output.data;
}

// libaom leaves through these when something is wrong with what it was given or it has no memory left.
// WebAssembly without exceptions has no such way out, so there the picture ends, with an error (make.go).
int setjmp(jmp_buf from) {
    (void)from;
    return 0;
}

_Noreturn void longjmp(jmp_buf to, int value) {
    (void)to;
    (void)value;
    __builtin_trap();
}

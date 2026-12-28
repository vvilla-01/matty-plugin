// What of libwebp makes a WebP that moves, one frame at a time, so that only the one being drawn and
// what has been made of the others is in memory.
#include <stdint.h>
#include <stdlib.h>

#include "webp/encode.h"
#include "webp/mux.h"

static WebPAnimEncoder* encoder;
static WebPConfig config;
static WebPPicture picture;
static WebPData made;

// begin starts a picture of width x height that plays loops times, 0 for ever, and answers where the
// pixels of each frame go: four bytes each, blue, green, red and how solid it is, row after row with
// nothing in between. 0 when there is no memory for it. Once in the life of the module.
uint8_t* begin(int width, int height, int loops, int quality, int method) {
  WebPAnimEncoderOptions options;
  if (encoder != NULL || !WebPAnimEncoderOptionsInit(&options) || !WebPConfigInit(&config) ||
      !WebPPictureInit(&picture)) {
    return NULL;
  }
  options.anim_params.loop_count = loops;
  // Lossy or lossless, whichever is the likelier for a frame: a drawing or a screen has few colours.
  options.allow_mixed = 1;
  // No whole frame after the first: they are for whoever jumps about in a picture.
  options.kmin = 0;
  options.kmax = 0;
  config.quality = quality;
  config.method = method;
  if (!WebPValidateConfig(&config)) return NULL;

  encoder = WebPAnimEncoderNew(width, height, &options);
  if (encoder == NULL) return NULL;
  picture.use_argb = 1;
  picture.width = width;
  picture.height = height;
  if (!WebPPictureAlloc(&picture) || picture.argb_stride != width) return NULL;
  return (uint8_t*)picture.argb;
}

// add takes what is there now as the frame shown from the moment at, in milliseconds. 0 is a failure.
int add(int at) {
  return encoder != NULL && WebPAnimEncoderAdd(encoder, &picture, at, &config);
}

// finish ends the picture at the moment at and answers where it lies, or 0; size is how long it is.
const uint8_t* finish(int at) {
  if (encoder == NULL || !WebPAnimEncoderAdd(encoder, NULL, at, NULL) ||
      !WebPAnimEncoderAssemble(encoder, &made)) {
    return NULL;
  }
  return made.bytes;
}

int size(void) { return (int)made.size; }

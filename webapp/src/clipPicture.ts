import {coverCrop} from './clipLogic';
import {makePicture} from './pictureMake';
import {getSnapshot} from './store';

// A clip's picture, taken in the browser from the clip's own video, so that a
// clip has one at once; the server makes one within minutes for a clip that
// has none (server/clips_frame.go). The editor takes it as a clip is published, and clips.ts
// for a clip that was left without.
//
// 640 × 360, filled edge to edge: a frame of another shape is cropped from the
// middle, never given bars. Bars that are part of the video itself are cropped
// away by the server (server/clips_picture.go), which has to do it for older
// pictures too; the size leaves enough between them to be worth showing.
const WIDTH = 640;
const HEIGHT = 360;

// A WebP where the server takes one, and a JPEG otherwise.
const WEBP_QUALITY = 0.82;
const JPEG_QUALITY = 0.8;

// For all the frames together, since a publish waits for the picture.
const TIMEOUT_MS = 8000;

// How bright a frame is on average, from 0 to 255: one at least this bright is
// taken as it comes, a darker one only if no other frame is brighter, and one
// that is all but black never.
const BRIGHT_ENOUGH = 24;
const BLACK = 4;

// One frame at one of the times given, in seconds of the file, as a WebP or
// a JPEG; or null when none can be had, or every one of them is black. From a
// <video> of its own, so one on show is not disturbed.
export function takeClipPicture(src: string, times: number[]): Promise<Blob | null> {
    if (src === '' || times.length === 0) {
        return Promise.resolve(null);
    }

    return new Promise((resolve) => {
        const video = document.createElement('video');
        let done = false;
        let best: {canvas: HTMLCanvasElement; light: number} | null = null;

        const finish = () => {
            if (done) {
                return;
            }

            done = true;
            window.clearTimeout(timer);
            video.removeAttribute('src');
            video.load();
            if (!best) {
                resolve(null);

                return;
            }

            const {canvas} = best;
            resolve(makePicture(() => canvas, {takes: getSnapshot().pictures?.types, webp: WEBP_QUALITY, jpeg: JPEG_QUALITY}));
        };

        // Out of time: the best frame so far, if there is one.
        const timer = window.setTimeout(finish, TIMEOUT_MS);

        const look = async () => {
            for (const at of times) {
                await seek(video, at);
                if (done) {
                    return;
                }

                const frame = draw(video);
                if (frame && frame.light > BLACK && (!best || frame.light > best.light)) {
                    best = frame;
                }
                if (best && best.light >= BRIGHT_ENOUGH) {
                    return;
                }
            }
        };

        video.muted = true;
        video.preload = 'auto';
        video.playsInline = true;
        video.addEventListener('loadeddata', () => {
            look().catch(() => undefined).then(finish);
        }, {once: true});
        video.addEventListener('error', finish, {once: true});
        video.src = src;
    });
}

// Moves to a time and waits for its frame. "seeked" can come a moment before
// the frame can be drawn, and drawing then gives a black one, so the frame
// itself is waited for where the browser can say, for a quarter of a second.
function seek(video: HTMLVideoElement, seconds: number): Promise<void> {
    return new Promise((resolve) => {
        const withCallback = video as HTMLVideoElement & {requestVideoFrameCallback?: (callback: () => void) => number};
        let shown = false;
        let landed = false;
        withCallback.requestVideoFrameCallback?.(() => {
            shown = true;
            if (landed) {
                resolve();
            }
        });
        video.addEventListener('seeked', () => {
            landed = true;
            if (shown) {
                resolve();

                return;
            }
            window.setTimeout(resolve, 250);
        }, {once: true});
        video.currentTime = seconds;
    });
}

// The frame on show, filling the picture, and how bright it is.
function draw(video: HTMLVideoElement): {canvas: HTMLCanvasElement; light: number} | null {
    const canvas = document.createElement('canvas');
    canvas.width = WIDTH;
    canvas.height = HEIGHT;
    const context = canvas.getContext('2d');
    const small = document.createElement('canvas');
    small.width = 32;
    small.height = 18;
    const sample = small.getContext('2d');
    if (!context || !sample || !video.videoWidth || !video.videoHeight) {
        return null;
    }

    const crop = coverCrop(video.videoWidth, video.videoHeight, WIDTH, HEIGHT);
    context.drawImage(video, crop.x, crop.y, crop.width, crop.height, 0, 0, WIDTH, HEIGHT);
    sample.drawImage(canvas, 0, 0, small.width, small.height);

    const {data} = sample.getImageData(0, 0, small.width, small.height);
    let total = 0;
    for (let index = 0; index < data.length; index += 4) {
        total += (0.299 * data[index]) + (0.587 * data[index + 1]) + (0.114 * data[index + 2]);
    }

    return {canvas, light: total / (data.length / 4)};
}

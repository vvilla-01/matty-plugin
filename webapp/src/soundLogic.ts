import type {SoundBoard, SoundEmoji, SoundWhy} from './types';

// The soundboard's rules that are only arithmetic (design/3.2.0.md 7.13):
// what the tiles are doing at a given moment, the words for why they are
// off, the trim's bounds, the emoji the chooser suggests, whether this browser
// may make sounds at all, and the bytes an upload carries. Pure, and with no
// imports but types, so build/check-sounds.mjs can load it as check-twitch.mjs
// loads twitchLogic.ts.

// A sound is a quarter of a second to six seconds long (7.6), its name 16
// characters at most (7.8).
export const SOUND_MIN_MS = 250;
export const SOUND_MAX_MS = 6000;
export const SOUND_NAME_MAX = 16;

// The wait after your own sound, when the server has not said how long it is:
// SoundCooldownSeconds' default.
export const SOUND_COOLDOWN_MS = 10000;

// What every tile is doing now. Fractions run from 0 to 1: done is how much
// of your sound has played, left how much of a wait is still to go.
export type BoardPhase =
    {kind: 'ready'} |
    {kind: 'playing'; id: string; done: number} |
    {kind: 'cooldown'; id: string; left: number; seconds: number} |
    {kind: 'busy'; left: number} |
    {kind: 'off'; why: OffWhy};

// Why the tiles are off: Mumble's reasons, or an admin's block, which the
// board carries beside them rather than in voice.why.
export type OffWhy = SoundWhy | 'blocked';

// ---- The server's clock, and what it has told ----

// The server says by its own clock when a sound ends, and a computer's can be
// seconds or minutes from it. So every answer and event says what time the
// server had (now), and this works out how far ahead of this device's clock
// that is; everything the server told is kept as it told it, and looked at by
// ahead + this clock.
//
// What a message took to get here cannot be known, only that it took
// something. So what it says is the least the server can be ahead, and the
// highest such word is the nearest: a late message moves nothing. An answer
// gives a most as well, by when it was asked for: a word above that is stale
// (one of the clocks was set), and goes. Told low, a tile is never ready
// before the server is.
export function clockAhead(ahead: number | null, now: unknown, at: number, askedAt?: number): number | null {
    if (typeof now !== 'number' || !Number.isFinite(now) || now <= 0) {
        return ahead;
    }

    const stale = ahead !== null && askedAt !== undefined && ahead > now - askedAt;

    return ahead === null || stale ? now - at : Math.max(ahead, now - at);
}

// Your own press, as the server answered it, with which sound it was.
export type OwnPlay = {id: string; startedAt: number; endsAt: number; cooldownUntil: number};

// What the server has told of who may play when, every time by its clock.
// said is when it said so: of two words on the same thing the later one
// counts, whichever got here last.
export type Waits = {
    own: OwnPlay | null;

    // Until when you wait, whichever tab or device your sound came from.
    wait: {until: number; said: number};

    // Until when anybody's sound plays, with the quiet after it, and from when
    // the bar under the head runs: when this sheet first heard of that sound.
    busy: {until: number; from: number; said: number};
};

export const NO_WAITS: Waits = {own: null, wait: {until: 0, said: 0}, busy: {until: 0, from: 0, said: 0}};

// The quiet after any sound, which busyUntil includes.
export const SOUND_GAP_MS = 250;

// Your own sound, over sooner than its start said: the server stops it when
// you mute, leave or move while it plays, and the wait counts from there. The
// word that anybody's sound ended is one on yours when it ended in the middle
// of it; the last tenth of a second is the packets', not a sound cut short.
// Up to 4.12.0 an event does not say when it was said, and what is taken for
// that can be a little early: by less than the shortest sound there is, whose
// start would read as an end otherwise.
const SAID_EARLY_MS = 240;

function cutShort(waits: Waits): Waits {
    const {own, busy} = waits;
    const ended = busy.until - SOUND_GAP_MS;
    if (!own || ended > busy.said + SAID_EARLY_MS || ended <= own.startedAt || ended > own.endsAt - 100) {
        return waits;
    }

    const cooldownUntil = own.cooldownUntil - (own.endsAt - ended);

    return {
        ...waits,
        own: {...own, endsAt: ended, cooldownUntil},
        wait: waits.wait.said > busy.said ? waits.wait : {until: cooldownUntil, said: busy.said},
    };
}

// That a sound plays until then, or has ended: from the event, or the board.
// A later word on the sound known of (it has ended, or was stopped early)
// leaves where its bar runs from, so the bar runs on and does not fill up
// again; another sound cannot start before the quiet after that one is over.
export function toldBusy(waits: Waits, until: number, said: number): Waits {
    const before = waits.busy;
    if (said < before.said) {
        return waits;
    }

    return cutShort({...waits, busy: {until, from: before.until > said ? before.from : said, said}});
}

// Until when you wait, 0 for not at all: from the board, the event, or a
// refused press. Sooner than your own sound's wait would end, that sound was
// stopped early. Said after that wait, it is about another sound, which you
// started on another device, and yours goes: the wait is not its tile's.
export function toldWait(waits: Waits, until: number, said: number): Waits {
    if (said < waits.wait.said) {
        return waits;
    }

    const own = waits.own && said < waits.own.cooldownUntil ? waits.own : null;
    const early = own ? own.cooldownUntil - Math.max(until, said) : 0;

    return {
        ...waits,
        own: own && early > 100 ? {...own, endsAt: own.endsAt - early, cooldownUntil: own.cooldownUntil - early} : own,
        wait: {until, said},
    };
}

// Your own sound has started. What the server has said since of the wait, or
// of its having ended, may have got here first.
export function toldPlay(waits: Waits, own: OwnPlay, said: number): Waits {
    const since = waits.wait;
    const started = cutShort({...waits, own, wait: {until: own.cooldownUntil, said}});

    return since.said > said ? toldWait(started, since.until, since.said) : started;
}

const unit = (value: number): number => Math.min(1, Math.max(0, value));

// In order: an admin's block, which no change in Mumble undoes; then Mumble
// saying no (muted, gone, the panel unable), because nothing can play; then
// your own sound while it plays; then your wait; then somebody else's sound.
// A board not yet loaded is ready, and draws no tiles.
export function boardPhase(board: SoundBoard | null, waits: Waits, now: number): BoardPhase {
    if (!board) {
        return {kind: 'ready'};
    }

    if (board.blocked) {
        return {kind: 'off', why: 'blocked'};
    }
    if (board.voice.why !== '') {
        return {kind: 'off', why: board.voice.why};
    }
    if (!board.bot.ok) {
        return {kind: 'off', why: 'bot_cannot'};
    }

    const {own, wait, busy} = waits;
    if (own && now < own.endsAt) {
        const length = Math.max(1, own.endsAt - own.startedAt);

        return {kind: 'playing', id: own.id, done: unit((now - own.startedAt) / length)};
    }

    if (now < wait.until) {
        const whole = own && own.cooldownUntil >= wait.until ?
            own.cooldownUntil - own.endsAt :
            board.limits?.cooldownMs || SOUND_COOLDOWN_MS;

        return {
            kind: 'cooldown',
            id: own ? own.id : '',
            left: unit((wait.until - now) / Math.max(1, whole)),
            seconds: Math.ceil((wait.until - now) / 1000),
        };
    }

    if (now < busy.until) {
        return {kind: 'busy', left: unit((busy.until - now) / Math.max(1, busy.until - busy.from))};
    }

    return {kind: 'ready'};
}

// How full your own sound's ring is. The one ring says both how far the sound
// is and how long you wait after it: it fills while the sound plays, is full
// as it ends, and empties the way it came until you may play again.
export const ringFill = (phase: BoardPhase): number => {
    switch (phase.kind) {
    case 'playing':
        return phase.done;
    case 'cooldown':
        return phase.left;
    default:
        return 0;
    }
};

// What of a phase is drawn as words, tiles and colours, and so by React: all
// but how far the ring or the bar has run, which the sheet moves by itself on
// every frame.
export const phaseKey = (phase: BoardPhase): string => {
    switch (phase.kind) {
    case 'playing':
        return `playing ${phase.id}`;
    case 'cooldown':
        return `cooldown ${phase.id} ${phase.seconds}`;
    case 'off':
        return `off ${phase.why}`;
    default:
        return phase.kind;
    }
};

// The sheet's line under SOUNDBOARD, while the tiles can be pressed or are
// only waiting (7.14). The reasons they are off are whyLine's.
//
// Two lines are shown here that 7.14 gives only to screen readers or to a
// refused press, so that what the dimmed tiles mean is on screen: the wait
// ("Ready again in 7 seconds", the screen readers' words without the full
// stop) and somebody else's sound ("Another sound is playing.", the first
// sentence of the busy refusal; nothing can be pressed meanwhile, so "try
// again" has nothing to answer). Both are one line at 304 px. While your own
// sound plays the line stays "Plays in {channel}". (The P1 preview's proposals
// to 7.14, approved with Victor's pick.)
export function noteOf(phase: BoardPhase, channel?: string): string {
    switch (phase.kind) {
    case 'cooldown':
        return `Ready again in ${phase.seconds} ${phase.seconds === 1 ? 'second' : 'seconds'}`;
    case 'busy':
        return 'Another sound is playing.';
    case 'off':
        return '';
    default:
        return channel ? `Plays in ${channel}` : '';
    }
}

// Adding a sound needs only a matched Mumble session, in any state (7.7):
// muted, deafened or suppressed people may add one (it makes no sound), and
// so may somebody whose sounds the plugin cannot play. Only Mumble out of reach,
// the reader gone from it, or an admin's block (which the server refuses an
// add for) stops it.
export const canAddWhile = (why: OffWhy): boolean => why !== 'bot_offline' && why !== 'not_in_voice' && why !== 'blocked';

// Why the tiles are off, in the words of design/3.2.0.md 7.14, with the
// server's name for the plugin (name.ts), which the caller hands over: this
// file imports nothing of the page's.
export function whyLine(why: OffWhy, name: string, channel?: string): string {
    const where = channel || 'your channel';
    switch (why) {
    case 'muted':
        return 'You’re muted in Mumble. Unmute to play sounds.';
    case 'deafened':
        return 'You’re deafened in Mumble. Undeafen to play sounds.';
    case 'suppressed':
        return 'Mumble isn’t letting you speak in this channel, so sounds are off.';
    case 'not_registered':
        return 'Sounds are only for registered Mumble names. Register yours on the Mumble server to use them.';
    case 'two_sessions':
        return 'You’re in Mumble twice. Leave one to play sounds.';
    case 'not_in_voice':
        return 'You’ve left Mumble.';
    case 'bot_offline':
        return `${name} can’t reach Mumble just now.`;
    case 'bot_cannot':
        return `${name} can’t play into ${where}: an admin needs to check its Mumble permissions.`;
    case 'blocked':
        return 'An admin has turned the soundboard off for you.';
    default:
        return '';
    }
}

// The trim: a window of a quarter of a second to six seconds inside the
// sound. Moving one end past six seconds from the other brings the other
// along, so the window slides rather than the handle stopping dead. The end
// moved gives way to keep the quarter of a second, unless it is against the
// sound's own start or end: then the other end does. A sound shorter than a
// quarter of a second is all of it.
export function clampTrim(inMs: number, outMs: number, durationMs: number, moved: 'in' | 'out'): {inMs: number; outMs: number} {
    const shortest = Math.min(SOUND_MIN_MS, durationMs);
    if (moved === 'in') {
        const wanted = Math.max(0, Math.min(inMs, outMs - shortest));
        const end = Math.min(durationMs, Math.max(outMs, wanted + shortest));
        const start = Math.max(0, Math.min(wanted, end - shortest));

        return {inMs: start, outMs: end - start > SOUND_MAX_MS ? start + SOUND_MAX_MS : end};
    }

    const end = Math.min(durationMs, Math.max(outMs, Math.max(0, inMs) + shortest));
    const start = Math.max(0, Math.min(inMs, end - shortest));

    return {inMs: end - start > SOUND_MAX_MS ? end - SOUND_MAX_MS : start, outMs: end};
}

// The shortest sound the server takes is a quarter of a second, at the
// encoder's 48 kHz.
const SHORTEST_SAMPLES = (SOUND_MIN_MS / 1000) * 48000;

// A sound shorter than that, which the trim keeps whole, with silence after
// it up to a quarter of a second; anything longer as it is. Silence lowers
// its measured loudness and never raises it, so the server's ceiling holds.
export function atLeastShortest(samples: Float32Array<ArrayBuffer>): Float32Array<ArrayBuffer> {
    if (samples.length >= SHORTEST_SAMPLES) {
        return samples;
    }

    const padded = new Float32Array(SHORTEST_SAMPLES);
    padded.set(samples);

    return padded;
}

// "2.4 s", as the readout, the tooltip and the trim say a length.
export function seconds(ms: number): string {
    return `${(Math.round(ms / 100) / 10).toFixed(1)} s`;
}

// Characters left in a name, counted as a person counts them.
export function nameLeft(name: string): number {
    return SOUND_NAME_MAX - Array.from(name).length;
}

// The roving tab stop: where an arrow key, Home or End goes from index in a
// grid of count tiles, columns to a row. -1 for a key that is not a move.
export function nextIndex(index: number, key: string, count: number, columns: number): number {
    const last = count - 1;
    switch (key) {
    case 'ArrowRight':
        return Math.min(last, index + 1);
    case 'ArrowLeft':
        return Math.max(0, index - 1);
    case 'ArrowDown':
        return index + columns <= last ? index + columns : index;
    case 'ArrowUp':
        return index - columns >= 0 ? index - columns : index;
    case 'Home':
        return 0;
    case 'End':
        return last;
    default:
        return -1;
    }
}

// The forty the chooser suggests before anybody types (7.13), each checked
// against model.SystemEmojis by a Go test in the build, with the unified code
// Mattermost files its picture under. 🔊 loud_sound first: a new sound's
// emoji until one is picked.
export const SUGGESTED_EMOJI: Array<{name: string; unified: string}> = [
    ['loud_sound', '1f50a'], ['tada', '1f389'], ['clap', '1f44f'], ['joy', '1f602'], ['rofl', '1f923'],
    ['scream', '1f631'], ['skull', '1f480'], ['fire', '1f525'], ['100', '1f4af'], ['boom', '1f4a5'],
    ['drum_with_drumsticks', '1f941'], ['trumpet', '1f3ba'], ['bell', '1f514'], ['rotating_light', '1f6a8'],
    ['ghost', '1f47b'], ['robot_face', '1f916'], ['goat', '1f410'], ['rooster', '1f413'], ['cat', '1f431'],
    ['dog', '1f436'], ['wolf', '1f43a'], ['cow', '1f42e'], ['frog', '1f438'], ['see_no_evil', '1f648'],
    ['eyes', '1f440'], ['+1', '1f44d'], ['-1', '1f44e'], ['wave', '1f44b'], ['pray', '1f64f'],
    ['muscle', '1f4aa'], ['heart', '2764-fe0f'], ['broken_heart', '1f494'], ['zzz', '1f4a4'],
    ['face_palm', '1f926'], ['crown', '1f451'], ['trophy', '1f3c6'], ['video_game', '1f3ae'],
    ['popcorn', '1f37f'], ['beer', '1f37a'], ['rocket', '1f680'],
].map(([name, unified]) => ({name, unified}));

export const DEFAULT_EMOJI: SoundEmoji = {kind: 'system', name: 'loud_sound', unified: '1f50a'};

// What a refused press, add, rename or delete says (7.14), by the server's
// code. A code with a reason of Mumble's own is whyLine's; time in seconds,
// rounded up, for the per-minute cap.
export function refusalLine(code: string, name: string, retryAfterMs = 0, channel?: string): string {
    const why = whyLine(code as OffWhy, name, channel);
    if (why !== '' && code !== 'not_in_voice') {
        return why;
    }

    switch (code) {
    case 'not_in_voice':
        return 'Join Mumble to add or change sounds.';
    case 'cooldown': {
        const left = Math.max(1, Math.ceil(retryAfterMs / 1000));

        return `Ready again in ${left} ${left === 1 ? 'second' : 'seconds'}.`;
    }
    case 'busy':
        return 'Another sound is playing. Try again in a moment.';
    case 'moved':
        // The server found the presser in another channel by the time the
        // sound would have started, and played nothing rather than play it
        // into the room they had left.
        return 'You moved channel in Mumble as you pressed. Press it again to play it there.';
    case 'too_many': {
        const left = Math.max(1, Math.ceil(retryAfterMs / 1000));

        return `That’s a lot of sounds this minute. Try again in ${left} ${left === 1 ? 'second' : 'seconds'}.`;
    }
    case 'gone':
        return 'That sound has been deleted.';
    case 'off':
        return 'The soundboard has been switched off.';
    case 'bad_sound':
        return `${name} couldn’t check that sound. Make it again from the file.`;
    case 'too_loud':
        return `That’s much louder than ${name} makes sounds. Make it again from the file.`;
    case 'silent':
        return 'That sounds silent.';
    case 'bad_name':
        return 'Give it a name of 16 characters at most, on one line.';
    case 'bad_emoji':
        return 'That emoji isn’t available here any more. Pick another.';
    case 'yours_full':
        return YOURS_FULL;
    case 'full':
        return BOARD_FULL;
    case 'not_yours':
        return 'Only whoever added a sound can change it.';
    case 'rate_limited':
        return 'That’s a lot just now. Try again in a minute.';
    default:
        return `${name} couldn’t reach its store. Try again.`;
    }
}

export const YOURS_FULL = 'You have 16 sounds, the most. Delete one to add another.';
export const BOARD_FULL = 'The board is full. Ask an admin to make room.';

// Why nobody can add one more here, or '' for a reason this doesn't know. The
// server's limits.left is the smaller of the person's own places and the
// board's, so it can't say which ran out: with a full board, somebody with two
// sounds was told that they had 16.
export const fullWords = (limits: {perPerson: number; total: number}, mine: number, all: number): string => {
    if (mine >= limits.perPerson) {
        return YOURS_FULL;
    }

    return all >= limits.total ? BOARD_FULL : '';
};
export const emptyBoard = (name: string): string => `No sounds yet. Add the first: a few seconds from a sound file, your microphone or a clip in ${name}.`;

// ---- Making a sound in the browser (7.2) ----

// What a browser is asked to encode with: mono, in 20 ms frames.
export type EncoderConfig = {
    codec: string;
    sampleRate: number;
    numberOfChannels: number;
    bitrate: number;
    bitrateMode: 'constant' | 'variable';
    opus: {frameDuration: number; complexity: number; signal?: 'music'};
};

// Mumble's own client default, a constant 40 kbit/s, which makes every packet
// 100 bytes. All there was until 4.12.0.
export const CONSTANT_CONFIG: EncoderConfig = {
    codec: 'opus',
    sampleRate: 48000,
    numberOfChannels: 1,
    bitrate: 40000,
    bitrateMode: 'constant',
    opus: {frameDuration: 20000, complexity: 10},
};

// Left to itself the encoder takes about half of a sound effect for speech and
// codes it as speech, in which a chime or a beep comes out rough, the more so
// the fewer bits there are. Told that it is music, it keeps to the way of
// coding that suits any sound.
const asMusic = (bitrate: number, bitrateMode: EncoderConfig['bitrateMode']): EncoderConfig => ({
    ...CONSTANT_CONFIG, bitrate, bitrateMode, opus: {...CONSTANT_CONFIG.opus, signal: 'music'},
});

// The settings tried, until one makes packets that fit. A variable bitrate
// spends bytes where the sound has something in it. Where a sound starts
// sharply one packet can be twice the others: past the server's 128 bytes, it
// is encoded again a little lower, and past that too, at a constant bitrate,
// whose packets are all 80 bytes. Over 95 sound effects that is 28 % less than
// the constant 40, with about as much noise against what the sound itself
// hides (35, 43 and 17 of them were done with the first, second and third).
//
// The last is for a browser that cannot be told what kind of sound it is.
export const ENCODER_CONFIGS: EncoderConfig[] = [
    asMusic(32000, 'variable'),
    asMusic(28000, 'variable'),
    asMusic(32000, 'constant'),
    CONSTANT_CONFIG,
];

// Whether a browser encodes as asked, by its answer to isConfigSupported. One
// that does not know a setting drops it from the config it echoes, and what
// its packets are then is anybody's guess; so supported alone is not enough.
export function encoderTakes(
    answer: {supported?: boolean; config?: {bitrateMode?: string; opus?: {signal?: string}}} | null | undefined,
    config: EncoderConfig,
): boolean {
    return Boolean(
        answer && answer.supported === true && answer.config && answer.config.bitrateMode === config.bitrateMode &&
        (config.opus.signal === undefined || answer.config.opus?.signal === config.opus.signal),
    );
}

// The server's bounds (7.8): 13 packets (a quarter of a second) to 301 (six
// seconds, and one more for the encoder's delay), each 1 to 128 bytes, no more
// than 40,000 bytes in all.
export const MIN_PACKETS = 13;
export const MAX_PACKETS = SOUND_MAX_MS / 20 + 1;
export const MAX_PACKET_BYTES = 128;
export const MAX_SECTION_BYTES = 40000;

// Whether the encoder's packets are ones the server will take. Checked before
// uploading, so a browser that encodes wrongly is told so rather than sending
// something that will be refused.
export function packetsFit(packets: Uint8Array[]): boolean {
    if (packets.length < MIN_PACKETS || packets.length > MAX_PACKETS) {
        return false;
    }
    if (packets.some((packet) => packet.length < 1 || packet.length > MAX_PACKET_BYTES)) {
        return false;
    }

    return sectionBytes(packets) <= MAX_SECTION_BYTES;
}

const sectionBytes = (packets: Uint8Array[]): number => packets.reduce((sum, packet) => sum + 2 + packet.length, 2);

// The packets section as the server stores and reads it: a count, then each
// packet's length and bytes, every number a big-endian (network order) u16.
export function packetSection(packets: Uint8Array[]): Uint8Array {
    const out = new Uint8Array(sectionBytes(packets));
    const view = new DataView(out.buffer);
    view.setUint16(0, packets.length);
    let at = 2;
    packets.forEach((packet) => {
        view.setUint16(at, packet.length);
        out.set(packet, at + 2);
        at += 2 + packet.length;
    });

    return out;
}

// The packets back out of a section, or null when the bytes are not one. A
// stored sound comes back with its header ("VNS2", when it was added, the
// count, the frame length and a checksum) in front, which is skipped.
export function readPackets(bytes: Uint8Array): Uint8Array[] | null {
    const header = bytes.length >= 47 && bytes[0] === 0x56 && bytes[1] === 0x4e && bytes[2] === 0x53 && bytes[3] === 0x32;
    if (header) {
        return readSection(bytes.subarray(47), new DataView(bytes.buffer, bytes.byteOffset + 12, 2).getUint16(0));
    }

    return readSection(bytes.subarray(2), bytes.length >= 2 ? new DataView(bytes.buffer, bytes.byteOffset, 2).getUint16(0) : -1);
}

function readSection(body: Uint8Array, count: number): Uint8Array[] | null {
    if (count < 1) {
        return null;
    }

    const view = new DataView(body.buffer, body.byteOffset, body.byteLength);
    const packets: Uint8Array[] = [];
    let at = 0;
    for (let index = 0; index < count; index += 1) {
        if (at + 2 > body.length) {
            return null;
        }
        const length = view.getUint16(at);
        if (length < 1 || at + 2 + length > body.length) {
            return null;
        }
        packets.push(body.subarray(at + 2, at + 2 + length));
        at += 2 + length;
    }

    return at === body.length ? packets : null;
}

const BASE64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

// Standard base64 with padding, as Go's encoding/base64 StdEncoding reads it.
export function toBase64(bytes: Uint8Array): string {
    let out = '';
    for (let at = 0; at < bytes.length; at += 3) {
        const a = bytes[at];
        const b = at + 1 < bytes.length ? bytes[at + 1] : 0;
        const c = at + 2 < bytes.length ? bytes[at + 2] : 0;
        out += BASE64[a >> 2] + BASE64[((a & 3) << 4) | (b >> 4)];
        out += at + 1 < bytes.length ? BASE64[((b & 15) << 2) | (c >> 6)] : '=';
        out += at + 2 < bytes.length ? BASE64[c & 63] : '=';
    }

    return out;
}

// The tile's tooltip: "Airhorn · added by Dave · 2.4 s".
export function tileTitle(sound: {name: string; owner: string; ms: number}): string {
    return `${sound.name} · added by ${sound.owner} · ${seconds(sound.ms)}`;
}

// What build/check-minify.mjs runs before and after minifying: shapes the web panel is written in
// that a minifier has got wrong. Nothing of the plugin imports this.

type Draft = {exact?: {ok: boolean}[], voice?: {in: boolean}, node?: {bad: boolean, cancel(): void, has(x: unknown): boolean}};

export function branches(draft: Draft, other: (n: number) => void) {
    if (draft.exact?.some((r) => r.ok)) {
        other(1);
        other(3);
        return;
    }
    other(2);
}

export function field(e: {disabled: boolean}, ref: {current: Draft['node'] | null}, say: (what: string) => void) {
    if (ref.current?.bad) {
        say('bad');
        return;
    }
    say(e.disabled ? 'off' : 'sent');
}

export function escape(e: {state: string}, ref: {current: Draft['node'] | null}, close: () => void) {
    if (!ref.current?.has(e.state)) {
        close();
    }
    ref.current?.cancel();
}

export function chain(a: {list: number[]}, n: Draft, set: (list: number[]) => void) {
    if (n.exact) {
        set([n.exact.length]);
    } else if (n.voice?.in) {
        set([]);
    } else {
        set(a.list);
    }
}

function versionOf(state: {step: string}, installing: string, latest: string): string {
    return (state.step === 'fetching' || state.step === 'handing') && installing ? installing : latest;
}

export function label(state: {step: string}, installing: string, latest: string): string {
    return `Install ${versionOf(state, installing, latest)}`;
}

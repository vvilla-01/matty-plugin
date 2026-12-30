import React from 'react';

import {newOwnToken, RequestError, showOwnToken} from '../client';
import type {OwnTokenAnswer} from '../client';
import {now as clockNow, onClockAdvance} from '../clock';
import {refreshIdentity} from '../identity';
import {setTokenUnseen, tokenUnseen, useTokenUnseen} from '../ownToken';
import {COPY_TOKEN, HIDDEN_TOKEN, NEW_TOKEN, NEW_TOKEN_QUESTION, OWN_TOKEN, TOKEN_COPIED, TOKEN_PICKED, tokenNews, whereItGoes} from '../ownTokenLogic';
import type {TokenUnseen} from '../ownTokenLogic';

// The linked reader's own bearer token, for one the server made
// (server/publishkeys.go), in the relink key's sheet: hidden, with Show, Copy
// and Make a new one.
//
// It is a password: whoever has it streams as the reader. So it is asked for on
// a press and never before, kept in this component's state and nowhere else,
// and gone again after a while, when its window is out of sight, and with the
// sheet.

const SHOWN_MS = 15000;
const COPIED_MS = 2000;

type Props = {
    // The linked stream, whose token it is.
    stream: string;

    // The address it goes with, or '' (memberLogic.ts whipShown).
    address: string;
    replaced: boolean;
};

export const OwnToken: React.FC<Props> = ({stream, address, replaced}) => {
    const [token, setToken] = React.useState('');
    const [busy, setBusy] = React.useState<'' | 'show' | 'copy' | 'new'>('');
    const [asking, setAsking] = React.useState(false);
    const [copied, setCopied] = React.useState(false);
    const [picked, setPicked] = React.useState(false);

    // Another token than they last saw came with an answer. "me" says so only
    // until then, or not at all, so it stays said while this is open; and after
    // that too, if the answer came and nobody could see it.
    const [news, setNews] = React.useState<TokenUnseen>('');
    const unseen = useTokenUnseen(stream);
    const said = tokenNews(replaced, unseen || news);
    const [error, setError] = React.useState('');
    const tokenRef = React.useRef<HTMLSpanElement | null>(null);
    const newRef = React.useRef<HTMLButtonElement | null>(null);
    const yesRef = React.useRef<HTMLButtonElement | null>(null);
    const copiedTimer = React.useRef(0);

    const alive = React.useRef(true);
    React.useEffect(() => {
        alive.current = true;

        return () => {
            alive.current = false;
            window.clearTimeout(copiedTimer.current);
        };
    }, []);

    // One on show as it is replaced is the old one.
    React.useEffect(() => {
        if (replaced) {
            setToken('');
        }
    }, [replaced]);

    // Shown, it hides itself after a while, by the lab's clock too, and at once
    // when its window is out of sight.
    React.useEffect(() => {
        if (token === '') {
            setPicked(false);

            return undefined;
        }

        const hide = () => setToken('');
        const hidden = () => {
            if (document.visibilityState === 'hidden') {
                hide();
            }
        };
        const shownAt = clockNow();
        const timer = window.setTimeout(hide, SHOWN_MS);
        const unclock = onClockAdvance(() => {
            if (clockNow() - shownAt >= SHOWN_MS) {
                hide();
            }
        });
        document.addEventListener('visibilitychange', hidden);

        return () => {
            window.clearTimeout(timer);
            unclock();
            document.removeEventListener('visibilitychange', hidden);
        };
    }, [token]);

    // The question takes the place of the button that asked it, and gives it
    // back: focus goes with it, both ways.
    const asked = React.useRef(false);
    React.useEffect(() => {
        if (asking) {
            asked.current = true;
            yesRef.current?.focus({preventScroll: true});
        } else if (asked.current) {
            asked.current = false;
            const active = document.activeElement;
            if (!active || active === document.body) {
                newRef.current?.focus({preventScroll: true});
            }
        }
    }, [asking]);

    const refused = (reason: unknown) => {
        if (!alive.current) {
            return;
        }
        setError(reason instanceof Error ? reason.message : String(reason));

        // What there is to offer is not what this page thinks, perhaps.
        if (reason instanceof RequestError && reason.status !== 0 && reason.status !== 429) {
            void refreshIdentity();
        }
    };

    const fetchIt = (what: 'show' | 'copy' | 'new', ask: () => Promise<OwnTokenAnswer>): Promise<string> => {
        setBusy(what);
        setError('');
        setPicked(false);

        return ask().then((answer) => {
            if (!answer || typeof answer.token !== 'string' || answer.token === '') {
                throw new Error('No bearer token came back. Try again in a moment.');
            }

            // The server counts it as seen from here on, whoever is there.
            if (what === 'new') {
                setTokenUnseen(stream, 'made');
            } else if (replaced || answer.replaced === true) {
                setTokenUnseen(stream, 'replaced');
            }
            if (replaced) {
                void refreshIdentity();
            }

            return answer.token;
        }, (reason: unknown) => {
            // No answer at all, though the server sees it through all the same.
            if (!(reason instanceof RequestError) || reason.status === 0) {
                if (replaced) {
                    setTokenUnseen(stream, 'replaced');
                } else if (what === 'new') {
                    setTokenUnseen(stream, 'unsure');
                }
            }
            throw reason;
        }).finally(() => {
            if (alive.current) {
                setBusy('');
            }
        });
    };

    // The reader has the token before them, or in their clipboard. Of one they
    // asked for themselves there is nothing more to say.
    const seen = (made: boolean) => {
        const what = tokenUnseen(stream);
        if (alive.current) {
            setNews((before) => (made ? '' : what || before));
        }
        if (what !== '') {
            setTokenUnseen(stream, '');
        }
    };

    const show = () => {
        if (busy !== '') {
            return;
        }
        if (token !== '') {
            setToken('');

            return;
        }

        fetchIt('show', showOwnToken).then((answer) => {
            if (alive.current && document.visibilityState !== 'hidden') {
                setToken(answer);
                seen(false);
            }
        }, refused);
    };

    const make = () => {
        if (busy !== '') {
            return;
        }

        // The old one is about to be worth nothing, and gone from the page the
        // new one is heard as it comes.
        setToken('');
        fetchIt('new', newOwnToken).then((answer) => {
            if (alive.current) {
                setAsking(false);
                if (document.visibilityState !== 'hidden') {
                    setToken(answer);
                    seen(true);
                }
            }
        }, (reason: unknown) => {
            if (alive.current) {
                setAsking(false);
            }
            refused(reason);
        });
    };

    // Where the clipboard is refused, it is shown and selected instead, for the
    // reader to copy themselves.
    const pick = (value: string) => {
        if (!alive.current) {
            return;
        }
        setToken(value);
        setPicked(true);
        seen(false);
        window.requestAnimationFrame(() => {
            const selection = window.getSelection();
            if (tokenRef.current && selection) {
                selection.selectAllChildren(tokenRef.current);
            }
        });
    };

    const done = () => {
        seen(false);
        if (!alive.current) {
            return;
        }
        setCopied(true);
        window.clearTimeout(copiedTimer.current);
        copiedTimer.current = window.setTimeout(() => setCopied(false), COPIED_MS);
    };

    const copy = () => {
        if (busy !== '') {
            return;
        }

        const wanted = token === '' ? fetchIt('copy', showOwnToken) : Promise.resolve(token);

        // Asked for before the token is here: a browser that lets a page write
        // to the clipboard only in answer to a press has forgotten the press by
        // the time the server has answered (Safari, and Firefox).
        let written: Promise<void> | null = null;
        if (token === '' && typeof ClipboardItem === 'function' && navigator.clipboard?.write) {
            try {
                written = navigator.clipboard.write([new ClipboardItem({'text/plain': wanted.then((value) => new Blob([value], {type: 'text/plain'}))})]);
                written.catch(() => undefined);
            } catch {
                written = null;
            }
        }

        wanted.then((value) => {
            const afterwards = navigator.clipboard?.writeText ? () => navigator.clipboard.writeText(value) : () => Promise.reject(new Error('no clipboard'));

            return (written ? written.catch(afterwards) : afterwards()).then(done, () => pick(value));
        }, refused);
    };

    return (
        <div className='vntv-owntoken'>
            {said === '' ? null : <p className='vntv-owntoken-news'>{said}</p>}

            <div className='vntv-owntoken-line'>
                <span className='vntv-owntoken-label'>{OWN_TOKEN}</span>
                <span
                    ref={tokenRef}
                    className='vntv-owntoken-value'
                    data-shown={token === '' ? undefined : 'true'}
                    aria-label={token === '' ? 'Hidden' : undefined}
                    role={token === '' ? 'img' : undefined}
                >{token === '' ? HIDDEN_TOKEN : token}</span>
            </div>

            <div className='vntv-token-actions'>
                <button
                    type='button'
                    className='vntv-sheet-action'
                    aria-label={token === '' ? 'Show your bearer token' : 'Hide your bearer token'}
                    aria-disabled={busy === '' ? undefined : true}
                    onClick={show}
                >{busy === 'show' ? 'Showing…' : (token === '' && 'Show') || 'Hide'}</button>
                <button
                    type='button'
                    className='vntv-sheet-action'
                    aria-label={COPY_TOKEN}
                    aria-disabled={busy === '' ? undefined : true}
                    onClick={copy}
                >{busy === 'copy' ? 'Copying…' : (copied && TOKEN_COPIED) || 'Copy'}</button>
                {asking ? null : (
                    <button
                        ref={newRef}
                        type='button'
                        className='vntv-sheet-action'
                        aria-disabled={busy === '' ? undefined : true}
                        onClick={() => {
                            if (busy === '') {
                                setError('');
                                setAsking(true);
                            }
                        }}
                    >{NEW_TOKEN}</button>
                )}
            </div>

            {asking ? (
                <div
                    className='vntv-owntoken-ask'
                    role='group'
                    aria-label={NEW_TOKEN}
                    onKeyDown={(event) => {
                        // The question first, and only then the sheet.
                        if (event.key === 'Escape') {
                            event.preventDefault();
                            event.stopPropagation();
                            if (busy === '') {
                                setAsking(false);
                            }
                        }
                    }}
                >
                    <p className='vntv-owntoken-question'>{NEW_TOKEN_QUESTION}</p>
                    <div className='vntv-token-actions'>
                        <button
                            ref={yesRef}
                            type='button'
                            className='vntv-sheet-primary'
                            aria-disabled={busy === '' ? undefined : true}
                            onClick={make}
                        >{busy === 'new' ? 'Making it…' : NEW_TOKEN}</button>
                        <button
                            type='button'
                            className='vntv-sheet-action'
                            aria-disabled={busy === '' ? undefined : true}
                            onClick={() => {
                                if (busy === '') {
                                    setAsking(false);
                                }
                            }}
                        >{'Cancel'}</button>
                    </div>
                </div>
            ) : null}

            <p className='vntv-lock-hint'>{whereItGoes(address)}</p>

            {/* Always there, so what is put in it is heard. */}
            <p
                className='vntv-lock-status'
                role='status'
                data-tone={error === '' ? undefined : 'error'}
            >{error || (picked && TOKEN_PICKED) || ''}</p>
            <span
                className='vntv-sr-only'
                role='status'
            >{(copied && TOKEN_COPIED) || (token === '' ? '' : 'Your bearer token is shown')}</span>
        </div>
    );
};

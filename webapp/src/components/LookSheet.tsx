import React from 'react';

import {bannerKindOf, bannerLook, rereadsBanner, usableCrop} from '../bannerLogic';
import {fetchLookPicture, lookPictureURL, removeLook, removeLookPicture, saveLook, setLookPictureCrop, uploadLookPicture} from '../client';
import {isPasteKey} from '../focusTrap';
import {
    chosenBackground,
    chosenPictureProblem,
    inputColor,
    LOOK_ACCENT,
    LOOK_BACKGROUND,
    LOOK_BLUR_PX,
    LOOK_CLEAR,
    LOOK_HEADING,
    LOOK_HINT,
    LOOK_NAME,
    LOOK_PICTURE_ACCEPT,
    LOOK_PICTURE_ADJUST,
    LOOK_PICTURE_CHOOSE,
    LOOK_PICTURE_HEADING,
    LOOK_PICTURE_HINT,
    LOOK_PICTURE_MAX_BYTES,
    LOOK_PICTURE_REMOVE,
    LOOK_PICTURE_REMOVE_ARMED,
    LOOK_PICTURE_REMOVED,
    LOOK_PICTURE_SAVED,
    LOOK_PREVIEW_DARK,
    LOOK_PREVIEW_LIGHT,
    LOOK_PREVIEW_LINE,
    LOOK_REMOVE,
    LOOK_REMOVE_ARMED,
    LOOK_REMOVED,
    LOOK_SAVED,
    LOOK_SCRIM,
    lookChange,
    PREVIEW_DARK_GROUND,
    PREVIEW_DARK_TEXT,
    PREVIEW_LIGHT_GROUND,
    PREVIEW_LIGHT_TEXT,
    readableRow,
    readsOnRow,
    rowColors,
    withChosenPicture,
} from '../lookLogic';
import type {LookEntry} from '../lookLogic';
import {holdOwnLook, loadLooks} from '../looks';
import {displayNameOf, profileOf} from '../mattermost';
import {useSnapshot} from '../store';
import {useTwoClicks} from '../twoClicks';
import {useLooks} from '../useLooks';

import {ImageCropper} from './ImageCropper';

// ---- Profile looks ----
//
// The reader's own colours and the picture behind their name, set from the
// same sheets as their banner, while an admin has looks on: a preview of
// their row in Matty's member list on a dark and a light theme, the three
// colours, each saved as it is chosen and answered by the server with the
// colours it will draw, and the picture, cut here to the row's shape (a GIF
// is sent whole with its part). What the server refuses is said in its own
// words.

type Field = 'name' | 'background' | 'accent';
type PickedPicture = {file: File; kind: 'still' | 'gif'; adjust: boolean};

const errorText = (reason: unknown): string => (reason instanceof Error ? reason.message : String(reason));

// A printable key or a paste stays in the section, as in the banner's.
const strayKey = (event: React.KeyboardEvent<HTMLElement>): boolean =>
    isPasteKey(event) || (event.key.length === 1 && !(event.ctrlKey || event.metaKey) && !event.altKey);

// One row of Matty's member list, as somebody with colorful names on sees
// it, on a dark or a light theme: the background, or the picture softened
// under the scrim, the face, the name and the second line in the colours
// the server gave (lookLogic.ts rowColors).
export const LookRow: React.FC<{entry: LookEntry | null; dark: boolean; name: string; picture?: {url: string; crop: number[] | null}}> = ({entry, dark, name, picture}) => {
    const colors = rowColors(entry, true, dark);
    const themeText = dark ? PREVIEW_DARK_TEXT : PREVIEW_LIGHT_TEXT;
    const look = picture ? bannerLook(picture.crop) : null;

    return (
        <div
            className='vntv-look-theme'
            style={{background: dark ? PREVIEW_DARK_GROUND : PREVIEW_LIGHT_GROUND}}
        >
            <span className='vntv-look-theme-word'>{dark ? LOOK_PREVIEW_DARK : LOOK_PREVIEW_LIGHT}</span>
            <div
                className='vntv-look-row'
                style={colors.background ? {background: colors.background} : undefined}
            >
                {picture && look ? (
                    <>
                        <span
                            className='vntv-look-picture'
                            aria-hidden={true}
                            style={{
                                backgroundImage: `url("${picture.url}")`,
                                backgroundSize: look.size,
                                backgroundPosition: look.position,
                                filter: `blur(${LOOK_BLUR_PX}px)`,
                            }}
                        />
                        <span
                            className='vntv-look-scrim'
                            aria-hidden={true}
                            style={{background: colors.scrim || '#000000', opacity: LOOK_SCRIM}}
                        />
                    </>
                ) : null}
                <span
                    className='vntv-look-face'
                    aria-hidden={true}
                >{Array.from(name)[0] || ''}</span>
                <span className='vntv-look-words'>
                    <span
                        className='vntv-look-name'
                        style={{color: colors.name || themeText}}
                    >{name}</span>
                    <span
                        className='vntv-look-line'
                        style={{color: colors.text || themeText}}
                    >{LOOK_PREVIEW_LINE}</span>
                </span>
            </div>
        </div>
    );
};

// A colour, saved when the person lets go of the picker (its change event),
// not at every step of a drag, and None to clear it.
const ColorField: React.FC<{label: string; value: string | undefined; busy: boolean; onDraft: (value: string) => void; onSave: (value: string) => void}> = ({label, value, busy, onDraft, onSave}) => {
    const input = React.useRef<HTMLInputElement | null>(null);
    const save = React.useRef(onSave);
    save.current = onSave;

    React.useEffect(() => {
        const element = input.current;
        if (!element) {
            return undefined;
        }

        const changed = () => save.current(element.value);
        element.addEventListener('change', changed);

        return () => element.removeEventListener('change', changed);
    }, []);

    return (
        <div className='vntv-look-field'>
            <label className='vntv-look-label'>
                <input
                    ref={input}
                    type='color'
                    className='vntv-look-color'
                    value={inputColor(value)}
                    disabled={busy}
                    onChange={(event) => onDraft(event.target.value)}
                />
                <span>{label}</span>
            </label>
            {value ? (
                <button
                    type='button'
                    className='vntv-sheet-action'
                    aria-disabled={busy ? true : undefined}
                    aria-label={`${label}: ${LOOK_CLEAR}`}
                    onClick={() => {
                        if (!busy) {
                            onSave('');
                        }
                    }}
                >{LOOK_CLEAR}</button>
            ) : null}
        </div>
    );
};

// pictures: whether pictures behind names are on (the snapshot's
// looks.pictures); the picture's part of the section shows only then.
export const ProfileLookSection: React.FC<{userId: string; pictures: boolean}> = ({userId, pictures}) => {
    const list = useLooks();
    const mine = list.people[userId] || null;
    const takes = useSnapshot().pictures?.types;
    const [draft, setDraft] = React.useState<{field: Field; value: string} | null>(null);
    const [picked, setPicked] = React.useState<PickedPicture | null>(null);
    const [busy, setBusy] = React.useState(false);
    const [problem, setProblem] = React.useState('');
    const [note, setNote] = React.useState('');
    const twice = useTwoClicks();
    const fileInput = React.useRef<HTMLInputElement | null>(null);

    const alive = React.useRef(true);
    React.useEffect(() => () => {
        alive.current = false;
    }, []);

    // The looks as the server has them now, as the section opens.
    React.useEffect(() => {
        void loadLooks();
    }, []);

    const name = displayNameOf(profileOf(userId)) || 'You';

    const begin = () => {
        setBusy(true);
        setProblem('');
        setNote('');
    };

    const done = (words: string) => {
        if (alive.current) {
            setBusy(false);
            setDraft(null);
            setPicked(null);
            setNote(words);
        }
    };

    const failed = (reason: unknown) => {
        if (!alive.current) {
            return;
        }

        setBusy(false);
        setDraft(null);
        setProblem(errorText(reason));
        if (rereadsBanner(reason)) {
            void loadLooks();
        }
    };

    // One colour, as chosen or cleared; the server answers with the look it
    // will draw, held at once.
    const saveField = (field: Field, value: string) => {
        begin();
        saveLook(lookChange(field, value)).then((entry) => {
            holdOwnLook(userId, {...entry, picture: entry.picture ?? mine?.picture});
            done(LOOK_SAVED);
        }).catch(failed);
    };

    const clearAll = (event: React.MouseEvent<HTMLButtonElement>) => {
        if (busy || !twice.press('clear', event)) {
            return;
        }

        begin();
        removeLook().then(() => {
            holdOwnLook(userId, mine?.picture ? {picture: mine.picture} : null);
            void loadLooks();
            done(LOOK_REMOVED);
        }).catch(failed);
    };

    // A picture changed: the colours drawn over it may have moved, so the
    // looks are read again.
    const pictureDone = (words: string) => {
        void loadLooks();
        done(words);
    };

    const send = (picture: Blob, crop?: number[]) => {
        begin();
        uploadLookPicture(picture, crop).then(() => pictureDone(LOOK_PICTURE_SAVED)).catch(failed);
    };

    const adjust = (crop: number[]) => {
        if (!mine?.picture) {
            return;
        }

        begin();
        setLookPictureCrop(crop, mine.picture.v).then(() => pictureDone(LOOK_PICTURE_SAVED)).catch(failed);
    };

    const choose = (file: File | undefined) => {
        if (!file) {
            return;
        }

        setProblem('');
        setNote('');
        const refused = chosenPictureProblem(file);
        if (refused !== '') {
            setProblem(refused);
            return;
        }

        setPicked({file, kind: bannerKindOf(file.type) === 'gif' ? 'gif' : 'still', adjust: false});
    };

    const startAdjust = () => {
        if (!mine?.picture || busy) {
            return;
        }

        begin();
        fetchLookPicture(userId, mine.picture.v).then((picture) => {
            if (alive.current) {
                setBusy(false);
                setPicked({file: new File([picture], 'row.gif', {type: 'image/gif'}), kind: 'gif', adjust: true});
            }
        }).catch(failed);
    };

    const removePicture = (event: React.MouseEvent<HTMLButtonElement>) => {
        if (busy || !twice.press('picture', event)) {
            return;
        }

        begin();
        removeLookPicture().then(() => pictureDone(LOOK_PICTURE_REMOVED)).catch(failed);
    };

    // The look as it stands, with a name being dragged drawn as chosen until
    // the server answers for it, and a background as the server will draw it,
    // with the name in its colour only where that reads there already.
    const under = Boolean(mine?.picture);
    const dragged = draft?.field === 'background' ? readableRow(draft.value, under) : null;
    const kept = (color: string | undefined) => (dragged && readsOnRow(color, dragged.ground, under) ? color : undefined);
    const shown: LookEntry | null = draft ? {
        ...(mine || {}),
        ...(draft.field === 'name' ? {nameOnDark: draft.value, nameOnLight: draft.value} : {}),
        ...(dragged ? {
            background: dragged.ground,
            chosenBackground: draft.value,
            text: dragged.text,
            nameOnDark: kept(mine?.nameOnDark),
            nameOnLight: kept(mine?.nameOnLight),
        } : {}),
    } : mine;
    const saved = mine?.picture ? {url: lookPictureURL(userId, mine.picture.v), crop: usableCrop(mine.picture.crop)} : undefined;

    const rows = (picture: {url: string; crop: number[] | null} | undefined) => {
        // A picture just chosen is drawn as the server will draw the look
        // with one, before it has answered for it.
        const entry = picture ? withChosenPicture(shown) : shown;

        return (
            <div className='vntv-look-preview'>
                <LookRow
                    entry={entry}
                    dark={true}
                    name={name}
                    picture={picture}
                />
                <LookRow
                    entry={entry}
                    dark={false}
                    name={name}
                    picture={picture}
                />
            </div>
        );
    };

    return (
        <section
            className='vntv-accounts-under vntv-banner-edit vntv-look-edit'
            aria-label={LOOK_HEADING}
            onKeyDown={(event) => {
                if (event.key !== 'Escape' && strayKey(event)) {
                    event.stopPropagation();
                }
            }}
        >
            <p className='vntv-accounts-heading'>{LOOK_HEADING}</p>
            {picked && pictures ? null : rows(saved)}

            <div className='vntv-look-fields'>
                <ColorField
                    label={LOOK_NAME}
                    value={draft?.field === 'name' ? draft.value : mine?.name}
                    busy={busy}
                    onDraft={(value) => setDraft({field: 'name', value})}
                    onSave={(value) => saveField('name', value)}
                />
                <ColorField
                    label={LOOK_BACKGROUND}
                    value={draft?.field === 'background' ? draft.value : chosenBackground(mine)}
                    busy={busy}
                    onDraft={(value) => setDraft({field: 'background', value})}
                    onSave={(value) => saveField('background', value)}
                />
                <ColorField
                    label={LOOK_ACCENT}
                    value={draft?.field === 'accent' ? draft.value : mine?.accent}
                    busy={busy}
                    onDraft={(value) => setDraft({field: 'accent', value})}
                    onSave={(value) => saveField('accent', value)}
                />
            </div>
            {mine && (mine.name || mine.background || mine.accent) ? (
                <div className='vntv-banner-actions'>
                    <button
                        type='button'
                        className='vntv-sheet-action vntv-unlink'
                        data-armed={twice.armed === 'clear' ? 'true' : undefined}
                        aria-disabled={busy ? true : undefined}
                        onClick={clearAll}
                    >{twice.armed === 'clear' ? LOOK_REMOVE_ARMED : LOOK_REMOVE}</button>
                </div>
            ) : null}
            <p className='vntv-hint'>{LOOK_HINT}</p>

            {pictures ? (
                <>
                    <p className='vntv-accounts-heading'>{LOOK_PICTURE_HEADING}</p>
                    {picked ? (
                        <ImageCropper
                            key={picked.file.name + String(picked.file.size) + String(picked.adjust)}
                            file={picked.file}
                            maxBytes={LOOK_PICTURE_MAX_BYTES}
                            takes={takes}
                            shape='row'
                            busy={busy}
                            initial={picked.adjust ? usableCrop(mine?.picture?.crop) : null}
                            onCancel={() => setPicked(null)}
                            onCrop={(cut) => send(cut)}
                            onRegion={picked.kind === 'gif' ? (crop) => (picked.adjust ? adjust(crop) : send(picked.file, crop)) : undefined}
                            preview={(url, crop) => rows({url, crop})}
                        />
                    ) : (
                        <div className='vntv-banner-actions'>
                            <button
                                type='button'
                                className='vntv-sheet-action'
                                aria-disabled={busy ? true : undefined}
                                onClick={() => {
                                    if (!busy) {
                                        fileInput.current?.click();
                                    }
                                }}
                            >{LOOK_PICTURE_CHOOSE}</button>
                            {mine?.picture?.type === 'gif' ? (
                                <button
                                    type='button'
                                    className='vntv-sheet-action'
                                    aria-disabled={busy ? true : undefined}
                                    onClick={startAdjust}
                                >{LOOK_PICTURE_ADJUST}</button>
                            ) : null}
                            {mine?.picture ? (
                                <button
                                    type='button'
                                    className='vntv-sheet-action vntv-unlink'
                                    data-armed={twice.armed === 'picture' ? 'true' : undefined}
                                    aria-disabled={busy ? true : undefined}
                                    onClick={removePicture}
                                >{twice.armed === 'picture' ? LOOK_PICTURE_REMOVE_ARMED : LOOK_PICTURE_REMOVE}</button>
                            ) : null}
                            <input
                                ref={fileInput}
                                type='file'
                                accept={LOOK_PICTURE_ACCEPT}
                                className='vntv-admin-file'
                                tabIndex={-1}
                                onChange={(event) => {
                                    choose(event.target.files?.[0]);
                                    event.target.value = '';
                                }}
                            />
                        </div>
                    )}
                    <p className='vntv-hint'>{LOOK_PICTURE_HINT}</p>
                </>
            ) : null}

            <p
                className='vntv-hint'
                role='status'
            >{note}</p>
            {problem !== '' && (
                <p
                    className='vntv-hint vntv-notice-error'
                    role='alert'
                >{problem}</p>
            )}
        </section>
    );
};

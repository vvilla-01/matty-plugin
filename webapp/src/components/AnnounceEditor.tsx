import React from 'react';
import {createPortal} from 'react-dom';

import {searchAnnouncementChannels, saveAnnouncement, testAnnouncement, uploadAnnouncementImage} from '../announceClient';
import type {AnnounceChannel, AnnounceSaved} from '../announceClient';
import {WEEKDAYS, contentProblem, draftProblem, linkWarnings, markedTexts, timeProblem, weekdayOfMonth} from '../announceLogic';
import type {AnnounceCard, AnnounceField, AnnounceKind, AnnounceNotify, Announcement} from '../announceLogic';
import {trapTab} from '../focusTrap';
import {pickedToSend} from '../pictureMake';
import {useTwoClicks} from '../twoClicks';

import {AnnouncePreview} from './AnnouncePreview';

// The announcement editor: a dialog over the whole window, the form on the
// left and the live preview on the right. Save sends it to the server, which
// checks it again and says in its own words what it cannot take; Send a test
// to me posts the draft to the admin's own messages with the bot, which
// notifies nobody and is in no history.

type Props = {
    initial: Announcement;
    names: Record<string, string>;
    hasCopies: boolean;
    botName: string;

    // Whether notices to ntfy are on (the ntfy section).
    ntfy: boolean;
    onClose: (saved?: AnnounceSaved) => void;
};

// The server's limit for an uploaded picture (maxAnnounceImageBytes).
const MAX_PICTURE_BYTES = 2 * 1024 * 1024;

type PictureKey = 'authorIcon' | 'thumb' | 'image' | 'footerIcon';

const PICTURES: Array<{key: PictureKey; label: string}> = [
    {key: 'authorIcon', label: 'Author picture'},
    {key: 'thumb', label: 'Small picture, top right'},
    {key: 'image', label: 'Large picture'},
    {key: 'footerIcon', label: 'Footer picture'},
];

const KINDS: Array<{kind: AnnounceKind; label: string}> = [
    {kind: 'once', label: 'Once'},
    {kind: 'days', label: 'Every few days'},
    {kind: 'weekly', label: 'Weekly'},
    {kind: 'monthly', label: 'Monthly'},
];

// An id for a label to point at, the same for the life of the control.
let made = 0;
function useStableId(): string {
    const id = React.useRef('');
    if (id.current === '') {
        made += 1;
        id.current = `announce-control-${made}`;
    }

    return id.current;
}

// Every IANA zone the browser knows, for the zone box's suggestions.
function knownZones(): string[] {
    const intl = Intl as unknown as {supportedValuesOf?: (key: string) => string[]};
    try {
        return intl.supportedValuesOf ? intl.supportedValuesOf('timeZone') : [];
    } catch {
        return [];
    }
}

// Also the fields of ntfy's card (AdminNtfy.tsx).
export const TextBox: React.FC<{label: string; value: string; onChange: (value: string) => void; long?: boolean; rows?: number; placeholder?: string; hint?: string; inputRef?: React.Ref<HTMLInputElement>; list?: string; type?: string}> = ({label, value, onChange, long, rows, placeholder, hint, inputRef, list, type}) => {
    const id = useStableId();

    return (
        <div className='vntv-announce-row'>
            <label
                className='vntv-announce-label'
                htmlFor={id}
            >{label}</label>
            {long ? (
                <textarea
                    id={id}
                    className='vntv-announce-input'
                    rows={rows || 4}
                    value={value}
                    placeholder={placeholder}
                    onChange={(event) => onChange(event.target.value)}
                />
            ) : (
                <input
                    ref={inputRef}
                    id={id}
                    className='vntv-announce-input'
                    type={type || 'text'}
                    value={value}
                    list={list}
                    placeholder={placeholder}
                    onChange={(event) => onChange(event.target.value)}
                />
            )}
            {hint ? <p className='vntv-admin-line vntv-admin-quiet'>{hint}</p> : null}
        </div>
    );
};

export const Check: React.FC<{label: string; checked: boolean; onChange: (checked: boolean) => void; hint?: string}> = ({label, checked, onChange, hint}) => (
    <div className='vntv-announce-row'>
        <label className='vntv-announce-check'>
            <input
                type='checkbox'
                checked={checked}
                onChange={(event) => onChange(event.target.checked)}
            />
            <span>{label}</span>
        </label>
        {hint ? <p className='vntv-admin-line vntv-admin-quiet'>{hint}</p> : null}
    </div>
);

export const AnnounceEditor: React.FC<Props> = ({initial, names, hasCopies, botName, ntfy, onClose}) => {
    const [draft, setDraft] = React.useState<Announcement>(initial);
    const [channelNames, setChannelNames] = React.useState<Record<string, string>>(names);
    const [editLast, setEditLast] = React.useState(false);
    const [busy, setBusy] = React.useState('');
    const [note, setNote] = React.useState('');
    const [error, setError] = React.useState('');
    const [query, setQuery] = React.useState('');
    const [found, setFound] = React.useState<{channels: AnnounceChannel[]; note: string}>({channels: [], note: ''});
    const dialog = React.useRef<HTMLDivElement | null>(null);
    const first = React.useRef<HTMLInputElement | null>(null);
    const twice = useTwoClicks();
    const zonesId = useStableId();
    const titleId = useStableId();
    const zones = React.useMemo(knownZones, []);
    const origin = window.location.origin;

    const dirty = JSON.stringify(draft) !== JSON.stringify(initial);

    React.useEffect(() => {
        first.current?.focus();
        const onKey = (event: KeyboardEvent) => trapTab(event, dialog.current);
        document.addEventListener('keydown', onKey, true);

        return () => document.removeEventListener('keydown', onKey, true);
    }, []);

    // Channels matching what is typed, a moment after typing stops.
    React.useEffect(() => {
        const asked = query.trim();
        if (asked === '') {
            setFound({channels: [], note: ''});
            return undefined;
        }
        let current = true;
        const timer = window.setTimeout(() => {
            searchAnnouncementChannels(asked).then((answer) => {
                if (current) {
                    setFound({channels: answer.channels, note: answer.note || ''});
                }
            }).catch((reason: unknown) => {
                if (current) {
                    setFound({channels: [], note: reason instanceof Error ? reason.message : String(reason)});
                }
            });
        }, 300);

        return () => {
            current = false;
            window.clearTimeout(timer);
        };
    }, [query]);

    const change = (next: Partial<Announcement>) => setDraft((was) => ({...was, ...next}));
    const changeCard = (next: Partial<AnnounceCard>) => setDraft((was) => ({...was, card: {...was.card, ...next}}));
    const changeSchedule = (next: Partial<Announcement['schedule']>) => setDraft((was) => ({...was, schedule: {...was.schedule, ...next}}));
    const changeField = (index: number, next: Partial<AnnounceField>) => setDraft((was) => ({
        ...was,
        card: {...was.card, fields: (was.card.fields || []).map((field, at) => (at === index ? {...field, ...next} : field))},
    }));

    // A schedule's times all being gone is said only for a new announcement
    // or a changed schedule, as the server says it: an old one-time
    // announcement can still have its last copy edited.
    const scheduleChanged = draft.id === '' || JSON.stringify(draft.schedule) !== JSON.stringify(initial.schedule);
    const problem = draftProblem(draft) || (scheduleChanged ? timeProblem(draft.schedule, Date.now()) : '');
    const warnings = linkWarnings(...markedTexts(draft));

    const cancel = (event: {detail: number}) => {
        if (!dirty || busy !== '' || twice.press('discard', event)) {
            onClose();
        }
    };

    const save = () => {
        setBusy('save');
        setNote('');
        setError('');
        saveAnnouncement(draft, editLast).then((saved) => onClose(saved)).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => setBusy(''));
    };

    const test = () => {
        setBusy('test');
        setNote('');
        setError('');
        testAnnouncement(draft).then(() => {
            setNote('Sent to your messages with the bot. Open them to see it as people will.');
        }).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => setBusy(''));
    };

    const upload = (key: PictureKey, file?: File) => {
        if (!file) {
            return;
        }
        setBusy(`upload:${key}`);
        setError('');

        // As a WebP where that is clearly smaller (pictureMake.ts).
        pickedToSend(file, MAX_PICTURE_BYTES).then(uploadAnnouncementImage).then((answer) => changeCard({[key]: answer.url})).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => setBusy(''));
    };

    const addChannel = (channel: AnnounceChannel) => {
        setChannelNames((was) => ({...was, [channel.id]: channel.name}));
        setDraft((was) => (was.channels.includes(channel.id) ? was : {...was, channels: [...was.channels, channel.id]}));
        setQuery('');
    };

    const s = draft.schedule;
    const c = draft.card;
    const fields = c.fields || [];

    return createPortal(
        <div
            className='vntv vntv-admin vntv-announce-backdrop'
            role='presentation'
        >
            <div
                ref={dialog}
                className='vntv-announce-dialog'
                role='dialog'
                aria-modal={true}
                aria-labelledby={titleId}
                onKeyDown={(event) => {
                    if (event.key === 'Escape') {
                        event.stopPropagation();
                        cancel({detail: 0});
                    }
                }}
            >
                <header className='vntv-announce-head'>
                    <h2
                        id={titleId}
                        className='vntv-announce-heading'
                    >{draft.id ? 'Edit announcement' : 'New announcement'}</h2>
                    <button
                        type='button'
                        className='vntv-pill'
                        aria-disabled={busy !== '' || contentProblem(draft) !== '' ? true : undefined}
                        onClick={() => {
                            if (busy === '' && contentProblem(draft) === '') {
                                test();
                            }
                        }}
                    >{busy === 'test' ? 'Sending…' : 'Send a test to me'}</button>
                    <button
                        type='button'
                        className='vntv-pill'
                        data-armed={twice.armed === 'discard' ? 'true' : undefined}
                        onClick={(event) => cancel(event)}
                    >{twice.armed === 'discard' ? 'Discard changes?' : 'Cancel'}</button>
                    <button
                        type='button'
                        className='vntv-pill'
                        data-tone='primary'
                        aria-disabled={busy !== '' || problem !== '' ? true : undefined}
                        onClick={() => {
                            if (busy === '' && problem === '') {
                                save();
                            }
                        }}
                    >{busy === 'save' ? 'Saving…' : 'Save'}</button>
                </header>

                <div className='vntv-announce-columns'>
                    <div className='vntv-announce-form'>
                        <TextBox
                            label='Name'
                            value={draft.name}
                            inputRef={first}
                            placeholder='Weekly app reminder'
                            hint='For this list only; nobody else sees it.'
                            onChange={(name) => change({name})}
                        />

                        <fieldset className='vntv-announce-group'>
                            <legend>{'Channels'}</legend>
                            <ul className='vntv-announce-chips'>
                                {draft.channels.map((channelId) => (
                                    <li key={channelId}>
                                        <span>{channelNames[channelId] || 'A channel that can’t be found'}</span>
                                        <button
                                            type='button'
                                            className='vntv-announce-chip-remove'
                                            aria-label={`Remove ${channelNames[channelId] || 'this channel'}`}
                                            onClick={() => change({channels: draft.channels.filter((other) => other !== channelId)})}
                                        >{'×'}</button>
                                    </li>
                                ))}
                            </ul>
                            <TextBox
                                label='Add a channel'
                                value={query}
                                placeholder='Search by name, or team/channel'
                                hint='A private channel is found by typing team/channel, the names in its address.'
                                onChange={setQuery}
                            />
                            {found.channels.length > 0 ? (
                                <ul className='vntv-announce-found'>
                                    {found.channels.map((channel) => (
                                        <li key={channel.id}>
                                            <button
                                                type='button'
                                                className='vntv-announce-found-pick'
                                                onClick={() => addChannel(channel)}
                                            >{channel.private ? `${channel.name} (private)` : channel.name}</button>
                                        </li>
                                    ))}
                                </ul>
                            ) : null}
                            {found.note ? <p className='vntv-admin-line vntv-admin-quiet'>{found.note}</p> : null}
                        </fieldset>

                        <fieldset className='vntv-announce-group'>
                            <legend>{'Message'}</legend>
                            <TextBox
                                label='Message'
                                long={true}
                                value={draft.message}
                                hint='Markdown works: **bold**, lists, and [words](https://example.com) for a link.'
                                onChange={(message) => change({message})}
                            />
                            <div className='vntv-announce-row'>
                                <label className='vntv-announce-label'>
                                    {'Notify'}
                                    <select
                                        className='vntv-announce-input'
                                        value={draft.notify}
                                        onChange={(event) => change({notify: event.target.value as AnnounceNotify})}
                                    >
                                        <option value=''>{'Nobody'}</option>
                                        <option value='here'>{'@here: people online in the channel'}</option>
                                        <option value='channel'>{'@channel: everybody in the channel'}</option>
                                    </select>
                                </label>
                            </div>
                        </fieldset>

                        <fieldset className='vntv-announce-group'>
                            <legend>{'Card'}</legend>
                            <div className='vntv-announce-row'>
                                <label className='vntv-announce-label'>
                                    {'Colour'}
                                    <span className='vntv-announce-colour'>
                                        <input
                                            type='color'
                                            aria-label='Pick a colour'
                                            value={/^#[0-9a-fA-F]{6}$/.test(c.color || '') ? c.color : '#1c58d9'}
                                            onChange={(event) => changeCard({color: event.target.value})}
                                        />
                                        <input
                                            className='vntv-announce-input'
                                            type='text'
                                            value={c.color || ''}
                                            placeholder='None'
                                            onChange={(event) => changeCard({color: event.target.value})}
                                        />
                                    </span>
                                </label>
                            </div>
                            <TextBox
                                label='Above the card'
                                value={c.pretext || ''}
                                long={true}
                                onChange={(pretext) => changeCard({pretext})}
                            />
                            <TextBox
                                label='Author name'
                                value={c.authorName || ''}
                                onChange={(authorName) => changeCard({authorName})}
                            />
                            <TextBox
                                label='Author link'
                                value={c.authorLink || ''}
                                placeholder='https://'
                                onChange={(authorLink) => changeCard({authorLink})}
                            />
                            <TextBox
                                label='Title'
                                value={c.title || ''}
                                onChange={(title) => changeCard({title})}
                            />
                            <TextBox
                                label='Title link'
                                value={c.titleLink || ''}
                                placeholder='https://'
                                onChange={(titleLink) => changeCard({titleLink})}
                            />
                            <TextBox
                                label='Text'
                                value={c.text || ''}
                                long={true}
                                onChange={(text) => changeCard({text})}
                            />
                            {fields.map((field, index) => (
                                <div
                                    key={index}
                                    className='vntv-announce-fieldrow'
                                >
                                    <TextBox
                                        label={`Field ${index + 1} title`}
                                        value={field.title}
                                        onChange={(title) => changeField(index, {title})}
                                    />
                                    <TextBox
                                        label={`Field ${index + 1} value`}
                                        value={field.value}
                                        long={true}
                                        rows={2}
                                        onChange={(value) => changeField(index, {value})}
                                    />
                                    <Check
                                        label='Beside the next field'
                                        checked={Boolean(field.short)}
                                        onChange={(short) => changeField(index, {short})}
                                    />
                                    <button
                                        type='button'
                                        className='vntv-pill'
                                        onClick={() => changeCard({fields: fields.filter((_, at) => at !== index)})}
                                    >{'Remove field'}</button>
                                </div>
                            ))}
                            {fields.length < 25 ? (
                                <button
                                    type='button'
                                    className='vntv-pill'
                                    onClick={() => changeCard({fields: [...fields, {title: '', value: '', short: false}]})}
                                >{'Add a field'}</button>
                            ) : null}
                            <TextBox
                                label='Footer'
                                value={c.footer || ''}
                                onChange={(footer) => changeCard({footer})}
                            />
                            {PICTURES.map((picture) => (
                                <div
                                    key={picture.key}
                                    className='vntv-announce-picture'
                                >
                                    <TextBox
                                        label={picture.label}
                                        value={c[picture.key] || ''}
                                        placeholder='https://'
                                        onChange={(value) => changeCard({[picture.key]: value})}
                                    />
                                    <label className='vntv-pill vntv-announce-upload'>
                                        {busy === `upload:${picture.key}` ? 'Uploading…' : 'Upload'}
                                        <input
                                            type='file'
                                            accept='image/png,image/jpeg,image/gif,image/webp,image/avif'
                                            disabled={busy !== ''}
                                            onChange={(event) => {
                                                upload(picture.key, event.target.files?.[0]);
                                                event.target.value = '';
                                            }}
                                        />
                                    </label>
                                </div>
                            ))}
                            <p className='vntv-admin-line vntv-admin-quiet'>{'A picture uploaded here can be opened by anybody who has its address. PNG, JPEG, GIF, WebP or AVIF, up to 2 MB.'}</p>
                        </fieldset>

                        <fieldset className='vntv-announce-group'>
                            <legend>{'When'}</legend>
                            <div
                                className='vntv-announce-kinds'
                                role='radiogroup'
                                aria-label='How often'
                            >
                                {KINDS.map((kind) => (
                                    <label
                                        key={kind.kind}
                                        className='vntv-announce-check'
                                    >
                                        <input
                                            type='radio'
                                            name={`${titleId}-kind`}
                                            checked={s.kind === kind.kind}
                                            onChange={() => changeSchedule({kind: kind.kind})}
                                        />
                                        <span>{kind.label}</span>
                                    </label>
                                ))}
                            </div>
                            <TextBox
                                label={s.kind === 'once' ? 'Date' : 'First day'}
                                type='date'
                                value={s.date}
                                onChange={(date) => changeSchedule({date})}
                            />
                            <TextBox
                                label='Time'
                                type='time'
                                value={s.time}
                                onChange={(time) => changeSchedule({time})}
                            />
                            {s.kind === 'days' ? (
                                <TextBox
                                    label='Every how many days'
                                    type='number'
                                    value={String(s.every ?? '')}
                                    onChange={(every) => changeSchedule({every: Number(every)})}
                                />
                            ) : null}
                            {s.kind === 'weekly' ? (
                                <div
                                    className='vntv-announce-days'
                                    role='group'
                                    aria-label='Days of the week'
                                >
                                    {WEEKDAYS.map((day, index) => (
                                        <label
                                            key={day}
                                            className='vntv-announce-check'
                                        >
                                            <input
                                                type='checkbox'
                                                checked={(s.weekdays || []).includes(index)}
                                                onChange={(event) => changeSchedule({
                                                    weekdays: event.target.checked ?
                                                        [...(s.weekdays || []), index] :
                                                        (s.weekdays || []).filter((other) => other !== index),
                                                })}
                                            />
                                            <span>{day.slice(0, 3)}</span>
                                        </label>
                                    ))}
                                </div>
                            ) : null}
                            {s.kind === 'once' ? null : (
                                <TextBox
                                    label='Last day (optional)'
                                    type='date'
                                    value={s.end || ''}
                                    onChange={(end) => changeSchedule({end})}
                                />
                            )}
                            <TextBox
                                label='Time zone'
                                value={s.zone}
                                list={zonesId}
                                placeholder='Europe/London'
                                onChange={(zone) => changeSchedule({zone})}
                            />
                            <datalist id={zonesId}>
                                {zones.map((zone) => (
                                    <option
                                        key={zone}
                                        value={zone}
                                    />
                                ))}
                            </datalist>
                            {s.kind === 'monthly' && weekdayOfMonth(s.date) ? (
                                <p className='vntv-admin-line vntv-admin-quiet'>{`The first day says which one: the ${weekdayOfMonth(s.date)} of every month.`}</p>
                            ) : null}
                        </fieldset>

                        <fieldset className='vntv-announce-group'>
                            <legend>{'ntfy'}</legend>
                            <Check
                                label='Also send it to ntfy'
                                checked={Boolean(draft.ntfy)}
                                hint={ntfy ? 'To the topic for announcements, each time it posts. Everybody who follows that topic gets it, whichever channels it posts in.' : 'Needs Send notices to ntfy, in the ntfy section of these settings.'}
                                onChange={(also) => change({ntfy: also})}
                            />
                        </fieldset>

                        <fieldset className='vntv-announce-group'>
                            <legend>{'Copies'}</legend>
                            <Check
                                label='Remove the previous copy when posting'
                                checked={draft.removePrevious}
                                hint={'Only a copy nobody but the bot has replied to is removed; one with replies is kept, and its history says so.'}
                                onChange={(removePrevious) => change({removePrevious})}
                            />
                            <Check
                                label='Pin the newest copy'
                                checked={draft.pinNewest}
                                hint='The copy before it is unpinned.'
                                onChange={(pinNewest) => change({pinNewest})}
                            />
                            {draft.id && hasCopies ? (
                                <Check
                                    label='Also change the last copy posted in each channel'
                                    checked={editLast}
                                    onChange={setEditLast}
                                />
                            ) : null}
                        </fieldset>
                    </div>

                    <div className='vntv-announce-side'>
                        <p className='vntv-admin-line vntv-admin-quiet'>{'Preview, drawn the way Mattermost draws it. Send a test to me to see it in every app.'}</p>
                        <AnnouncePreview
                            announcement={draft}
                            botName={botName}
                            origin={origin}
                        />
                        {warnings.map((warning) => (
                            <p
                                key={warning}
                                className='vntv-admin-callout'
                                data-tone='warning'
                            >{warning}</p>
                        ))}
                        {problem === '' ? null : <p className='vntv-admin-line vntv-admin-quiet'>{problem}</p>}
                        <p
                            className='vntv-admin-status'
                            role='status'
                        >{note}</p>
                        <p
                            className='vntv-admin-status'
                            data-tone='error'
                            role='alert'
                        >{error}</p>
                    </div>
                </div>
            </div>
        </div>,
        document.body,
    );
};

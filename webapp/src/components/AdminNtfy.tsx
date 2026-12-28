import React from 'react';

import {fetchNtfy, retractNtfy, sendNtfy, testNtfy} from '../client';
import {PLUGIN_ID} from '../manifest';
import {
    NTFY_MOST_BUTTONS, NTFY_PRIORITIES, blankNtfyButton, blankNtfyDraft, ntfyCanTakeBack, ntfyDraftProblem, ntfyEntryLine, ntfyEntryNote, ntfyHead,
    ntfyLines, ntfyMayChange, ntfyRequest, ntfyRoom, ntfySavedKey, ntfySentWords, ntfyTestWords, ntfyWritten,
} from '../ntfyAdmin';
import type {NtfyButton, NtfyDraft, NtfyEntry, NtfyStatus} from '../ntfyAdmin';

import {AdminCard, AdminHead, AdminPill, AdminStatus, useCardConfirm, useCardFocus} from './adminParts';
import {Check, TextBox} from './AnnounceEditor';

// The card of System Console > Plugins > Matty > ntfy: whether notices get
// through, a test, a notice of the admin's own with everything ntfy can do
// with one, and the last ones sent, each of which can be taken back. The words
// come from ntfyAdmin.ts.
//
// It edits no setting, so it takes no value prop and never calls onChange.
// Everything here acts at once, with the settings as saved.

type Props = {
    id?: string;
    label?: string;
    disabled?: boolean;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

// How many of the last notices are shown before the rest is asked for.
const FEW = 5;

// How long until the card looks again while something waits (ms).
const AGAIN = 20 * 1000;

const words = (reason: unknown): string => (reason instanceof Error ? reason.message : String(reason));

const Choice: React.FC<{label: string; value: string; options: Array<{value: string; label: string}>; onChange: (value: string) => void}> = ({label, value, options, onChange}) => (
    <div className='vntv-announce-row'>
        <label className='vntv-announce-label'>
            {label}
            <select
                className='vntv-announce-input'
                value={value}
                onChange={(event) => onChange(event.target.value)}
            >
                {options.map((option) => (
                    <option
                        key={option.value}
                        value={option.value}
                    >{option.label}</option>
                ))}
            </select>
        </label>
    </div>
);

const ButtonFields: React.FC<{button: NtfyButton; at: number; change: (next: Partial<NtfyButton>) => void; remove: () => void}> = ({button, at, change, remove}) => (
    <fieldset className='vntv-announce-group'>
        <legend>{`Button ${at + 1}`}</legend>
        <Choice
            label='What it does'
            value={button.action}
            options={[{value: 'view', label: 'Opens an address'}, {value: 'copy', label: 'Copies a text'}, {value: 'http', label: 'Has the phone send a request'}]}
            onChange={(action) => change({action: action as NtfyButton['action']})}
        />
        <TextBox
            label='Label'
            value={button.label}
            onChange={(label) => change({label})}
        />
        <TextBox
            label={button.action === 'copy' ? 'Text to copy' : 'Address'}
            value={button.target}
            placeholder={button.action === 'copy' ? undefined : 'https://'}
            onChange={(target) => change({target})}
        />
        {button.action === 'http' ? (
            <>
                <Choice
                    label='Method'
                    value={button.method}
                    options={['POST', 'GET', 'PUT', 'PATCH', 'DELETE'].map((method) => ({value: method, label: method}))}
                    onChange={(method) => change({method})}
                />
                <TextBox
                    label='Headers'
                    value={button.headers}
                    long={true}
                    rows={2}
                    placeholder='Name: value'
                    hint='One to a line. Everybody who can read the topic can read them, a password in one too.'
                    onChange={(headers) => change({headers})}
                />
                <TextBox
                    label='Body'
                    value={button.body}
                    long={true}
                    rows={2}
                    onChange={(body) => change({body})}
                />
            </>
        ) : null}
        <Check
            label='Pressing it clears the notice'
            checked={button.clear}
            onChange={(clear) => change({clear})}
        />
        <button
            type='button'
            className='vntv-pill'
            onClick={(event) => {
                // The second click of a double one lands on the next button,
                // which has moved up.
                if (event.detail < 2) {
                    remove();
                }
            }}
        >{'Remove button'}</button>
    </fieldset>
);

// The fields of a notice: the four that every notice has, and the rest folded
// away under one line.
const Composer: React.FC<{
    draft: NtfyDraft;
    status: NtfyStatus;
    problem: string;
    whenRef: React.Ref<HTMLInputElement>;
    change: (next: Partial<NtfyDraft>) => void;
}> = ({draft, status, problem, whenRef, change}) => {
    const topics = React.useMemo(() => Array.from(new Set([status.topic, status.announceTopic].filter((topic) => topic !== ''))), [status.topic, status.announceTopic]);
    const first = React.useRef<HTMLInputElement | null>(null);
    const [more, setMore] = React.useState(false);
    React.useEffect(() => first.current?.focus(), []);
    const changeButton = (index: number, next: Partial<NtfyButton>) => change({buttons: draft.buttons.map((button, at) => (at === index ? {...button, ...next} : button))});

    return (
        <div className='vntv-ntfy-form'>
            <TextBox
                label='Title'
                value={draft.title}
                inputRef={first}
                onChange={(title) => change({title})}
            />
            <TextBox
                label='Message'
                long={true}
                value={draft.message}
                hint={ntfyRoom(draft.message) || 'Markdown works: **bold**, lists, and [words](https://example.com) for a link.'}
                onChange={(message) => change({message})}
            />
            <Choice
                label='Priority'
                value={String(draft.priority)}
                options={NTFY_PRIORITIES.map((priority) => ({value: String(priority.value), label: priority.label}))}
                onChange={(priority) => change({priority: Number(priority)})}
            />
            <TextBox
                label='Topic'
                value={draft.topic}
                placeholder={status.topic}
                hint={topics.length > 1 ? `Empty is ${status.topic}. Announcements go to ${status.announceTopic}.` : `Empty is ${status.topic}.`}
                onChange={(topic) => change({topic})}
            />
            <button
                type='button'
                className='vntv-pill'
                aria-expanded={more}
                onClick={() => setMore(!more)}
            >{more ? 'Fewer options' : 'More options'}</button>
            {more ? null : <p className='vntv-admin-line vntv-admin-quiet vntv-ntfy-hint'>{'Tags, a link, a picture, buttons, a time to send it at, and more.'}</p>}
            <div
                className='vntv-ntfy-more'
                hidden={!more}
            >
                <TextBox
                    label='Tags'
                    value={draft.tags}
                    placeholder='warning, server'
                    hint='Separated by commas. The name of an emoji, such as tada or warning, shows as that emoji in front of the title.'
                    onChange={(tags) => change({tags})}
                />
                <TextBox
                    label='Opens on a tap'
                    value={draft.click}
                    placeholder='https://'
                    onChange={(click) => change({click})}
                />
                <TextBox
                    label='Picture or file'
                    value={draft.attach}
                    placeholder='https://'
                    hint='Its address, which the phones have to be able to reach. A picture shows in the notice.'
                    onChange={(attach) => change({attach})}
                />
                {draft.attach.trim() === '' ? null : (
                    <TextBox
                        label='Name of the file'
                        value={draft.filename}
                        placeholder='Taken from its address'
                        onChange={(filename) => change({filename})}
                    />
                )}
                <TextBox
                    label='Icon'
                    value={draft.icon}
                    placeholder='https://'
                    hint='The address of a small PNG or JPEG picture. Android only.'
                    onChange={(icon) => change({icon})}
                />
                {draft.buttons.map((button, index) => (
                    <ButtonFields
                        key={button.id}
                        button={button}
                        at={index}
                        change={(next) => changeButton(index, next)}
                        remove={() => change({buttons: draft.buttons.filter((_, at) => at !== index)})}
                    />
                ))}
                {draft.buttons.length < NTFY_MOST_BUTTONS ? (
                    <button
                        type='button'
                        className='vntv-pill'
                        onClick={() => change({buttons: [...draft.buttons, blankNtfyButton()]})}
                    >{'Add a button'}</button>
                ) : null}
                <TextBox
                    label='Send it at'
                    type='datetime-local'
                    inputRef={whenRef}
                    value={draft.at}
                    hint='In your own time, up to 3 days ahead. Empty is now.'
                    onChange={(at) => change({at})}
                />
                <TextBox
                    label='Also by email to'
                    value={draft.email}
                    hint='Only where the ntfy server is set up to send email.'
                    onChange={(email) => change({email})}
                />
                <TextBox
                    label='Also by phone call to'
                    value={draft.call}
                    placeholder='+15551234567'
                    hint='Only where the ntfy server is set up for calls and has verified the number.'
                    onChange={(call) => change({call})}
                />
                <Check
                    label='Do not keep it for phones that are away just now'
                    checked={draft.notKept}
                    onChange={(notKept) => change({notKept})}
                />
                <Check
                    label='Do not pass it to Google’s push service'
                    checked={draft.noFirebase}
                    hint='Phones that get their notices that way then see it only once their ntfy app looks.'
                    onChange={(noFirebase) => change({noFirebase})}
                />
            </div>
            {problem === '' ? null : <p className='vntv-admin-line vntv-admin-quiet'>{problem}</p>}
        </div>
    );
};

export const AdminNtfy: React.FC<Props> = ({id, label, disabled, config}) => {
    const [status, setStatus] = React.useState<NtfyStatus | null>(null);
    const [loadError, setLoadError] = React.useState('');
    const [busy, setBusy] = React.useState('load');
    const [note, setNote] = React.useState('');
    const [error, setError] = React.useState('');
    const [draft, setDraft] = React.useState<NtfyDraft | null>(null);
    const [all, setAll] = React.useState(false);
    const {statusRef, focus} = useCardFocus();
    const confirm = useCardConfirm(() => {
        setNote('');
        setError('');
    });

    // Only the newest answer is used.
    const latest = React.useRef(0);
    const load = React.useCallback(() => {
        const ticket = ++latest.current;

        return fetchNtfy().then((next) => {
            if (ticket === latest.current) {
                setStatus(next);
                setLoadError('');
            }
        }).catch((reason: unknown) => {
            if (ticket === latest.current) {
                setLoadError(words(reason));
            }
        });
    }, []);

    // What is under way stays so: a Save meanwhile must not let it be pressed
    // a second time.
    const saved = ntfySavedKey(config?.PluginSettings?.Plugins?.[PLUGIN_ID]);
    React.useEffect(() => {
        setBusy((was) => (was === '' ? 'load' : was));
        load().then(() => setBusy((was) => (was === 'load' ? '' : was)));

        return () => {
            latest.current++;
        };
    }, [load, saved]);

    const again = busy === '' && status !== null && ntfyMayChange(status);
    React.useEffect(() => {
        if (!again) {
            return undefined;
        }
        const timer = window.setInterval(() => {
            if (!document.hidden) {
                load();
            }
        }, AGAIN);

        return () => window.clearInterval(timer);
    }, [again, load]);

    // One thing at a time, and then how it stands is read again.
    const act = (key: string, work: () => Promise<void>) => {
        setBusy(key);
        setNote('');
        setError('');
        work().catch((reason: unknown) => setError(words(reason))).then(load).then(() => setBusy(''));
    };

    const test = () => act('test', () => testNtfy().then((answer) => {
        const said = ntfyTestWords(answer.results);
        setNote(said.note);
        setError(said.error);
    }));

    const problem = draft ? ntfyDraftProblem(draft, Date.now()) : '';
    const when = React.useRef<HTMLInputElement | null>(null);
    const send = () => {
        if (when.current?.validity.badInput) {
            // A date with no time yet is an empty value, which means now. The
            // browser tells of it only here.
            setNote('');
            setError('Send it at has only part of a date and time. Fill in the rest, or empty it.');
            return;
        }
        if (draft && status && problem === '') {
            act('send', () => sendNtfy(ntfyRequest(draft)).then(() => {
                setNote(ntfySentWords(draft, status));
                setDraft(null);
            }));
        }
    };

    const cancel = (event: {detail: number}) => {
        if (draft && (!ntfyWritten(draft) || confirm.press('cancel', 'Press again to throw away what you wrote.', event))) {
            confirm.disarm();
            setError('');
            setDraft(null);
        }
    };

    const takeBack = (entry: NtfyEntry, event: {detail: number}) => {
        if (confirm.press(`back:${entry.id}`, 'Press again to take it off everybody’s phone.', event)) {
            confirm.disarm();
            act(`back:${entry.id}`, () => retractNtfy(entry.id).then(() => setNote('Taken back.')));
        }
    };

    const ready = Boolean(status && status.on && !status.problem) && !disabled;
    let head = 'Reading…';
    if (status) {
        head = ntfyHead(status);
    } else if (loadError !== '') {
        head = 'How it stands could not be read.';
    }

    return (
        <AdminCard
            id={id}
            label={label}
            focus={focus}
        >
            <AdminHead instant={true}>{head}</AdminHead>
            {(status ? ntfyLines(status) : []).map((line) => (line.tone === 'warning' || line.tone === 'error' ? (
                <div
                    key={line.text}
                    className='vntv-admin-callout'
                    data-tone={line.tone}
                >
                    <p className='vntv-admin-line'>{line.text}</p>
                </div>
            ) : (
                <p
                    key={line.text}
                    className={line.tone === 'quiet' ? 'vntv-admin-line vntv-admin-quiet' : 'vntv-admin-line'}
                >{line.text}</p>
            )))}

            {draft && status ? (
                <Composer
                    draft={draft}
                    status={status}
                    problem={problem}
                    whenRef={when}
                    change={(next) => setDraft((was) => (was ? {...was, ...next} : was))}
                />
            ) : null}

            {/* With keys, so that Send is never the button that becomes Send a
                test under a key still held down. */}
            <div className='vntv-admin-actions'>
                {draft ? (
                    <>
                        <AdminPill
                            key='send'
                            tone='primary'
                            off={!ready || problem !== ''}
                            waiting={busy !== ''}
                            working={busy === 'send'}
                            workingWords='Sending…'
                            onPress={send}
                        >{'Send'}</AdminPill>
                        <AdminPill
                            key='cancel'
                            waiting={busy !== ''}
                            confirms={true}
                            armed={confirm.armed === 'cancel'}
                            onPress={cancel}
                        >{'Cancel'}</AdminPill>
                    </>
                ) : (
                    <>
                        <AdminPill
                            key='test'
                            tone='primary'
                            off={!ready}
                            waiting={busy !== ''}
                            working={busy === 'test'}
                            workingWords='Sending…'
                            onPress={test}
                        >{'Send a test'}</AdminPill>
                        <AdminPill
                            key='write'
                            off={!ready}
                            waiting={busy !== ''}
                            onPress={() => {
                                setNote('');
                                setError('');
                                setDraft(blankNtfyDraft());
                            }}
                        >{'Write a notice'}</AdminPill>
                        <AdminPill
                            key='refresh'
                            waiting={busy !== ''}
                            working={busy === 'refresh'}
                            workingWords='Reading…'
                            onPress={() => act('refresh', () => Promise.resolve())}
                        >{'Refresh'}</AdminPill>
                    </>
                )}
            </div>

            <AdminStatus
                ref={statusRef}
                note={confirm.hint || note}
                error={error || loadError}
            />

            {status && status.waiting.length > 0 ? (
                <>
                    <h4 className='vntv-admin-sub'>{'Waiting'}</h4>
                    <ul className='vntv-admin-list'>
                        {status.waiting.map((notice) => (
                            <li
                                key={notice.id}
                                className='vntv-admin-row'
                            >
                                <div className='vntv-admin-row-main'>
                                    <p className='vntv-admin-row-title'><span className='vntv-admin-row-name'>{notice.title}</span></p>
                                    <p className='vntv-admin-row-meta'>{ntfyEntryLine(notice)}</p>
                                </div>
                            </li>
                        ))}
                    </ul>
                </>
            ) : null}

            {status && status.log.length > 0 ? (
                <>
                    <h4 className='vntv-admin-sub'>{'Last notices'}</h4>
                    <ul className='vntv-admin-list'>
                        {(all ? status.log : status.log.slice(0, FEW)).map((entry, index) => {
                            const said = ntfyEntryNote(entry, status.now);

                            return (
                                <li
                                    key={`${entry.id}-${entry.at}-${index}`}
                                    className='vntv-admin-row'
                                    data-state={entry.error ? 'failed' : undefined}
                                >
                                    <div className='vntv-admin-row-main'>
                                        <p className='vntv-admin-row-title'><span className='vntv-admin-row-name'>{entry.title}</span></p>
                                        <p className='vntv-admin-row-meta'>{ntfyEntryLine(entry)}</p>
                                        {said ? <div className='vntv-admin-row-text'>{said}</div> : null}
                                    </div>
                                    {ntfyCanTakeBack(entry, status) ? (
                                        <AdminPill
                                            off={!ready}
                                            waiting={busy !== ''}
                                            working={busy === `back:${entry.id}`}
                                            workingWords='Taking back…'
                                            confirms={true}
                                            armed={confirm.armed === `back:${entry.id}`}
                                            label={`Take back ${entry.title}`}
                                            onPress={(event) => takeBack(entry, event)}
                                        >{'Take back'}</AdminPill>
                                    ) : null}
                                </li>
                            );
                        })}
                    </ul>
                    {status.log.length > FEW ? (
                        <div className='vntv-admin-actions'>
                            <AdminPill
                                onPress={() => setAll(!all)}
                            >{all ? 'Show fewer' : `Show all ${status.log.length}`}</AdminPill>
                        </div>
                    ) : null}
                </>
            ) : null}
        </AdminCard>
    );
};

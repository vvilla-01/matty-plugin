import React from 'react';

import {deleteAnnouncement, fetchAnnouncementHistory, fetchAnnouncements, pauseAnnouncement, postAnnouncementNow} from '../announceClient';
import type {AnnounceList, AnnounceSaved} from '../announceClient';
import {READY_MADE, blankAnnouncement, copyWords, duplicateOf, pauseWords, postNowWords, scheduleWords, todayIn, whenWords} from '../announceLogic';
import type {AnnounceCopy, AnnounceView, Announcement} from '../announceLogic';
import {PLUGIN_ID} from '../manifest';

import {AdminCard, AdminHead, AdminPill, AdminStatus, useCardConfirm, useCardFocus} from './adminParts';
import {AnnounceEditor} from './AnnounceEditor';

// Announcements, in System Console > Plugins > Matty > Announcements: every
// one with when it posts next and what it posted last, and Edit, Duplicate,
// Pause or Resume, Post now, History and Delete. New and Edit open the
// editor over the whole window (AnnounceEditor.tsx). Everything here acts at
// once, through the plugin's own routes; the page's Save button is only for
// Post announcements, which says whether anything posts at all.

type Props = {
    id?: string;
    label?: string;
    disabled?: boolean;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

type Editing = {draft: Announcement; names: Record<string, string>; hasCopies: boolean};
type History = {id: string; copies: AnnounceCopy[]; names: Record<string, string>};

const plain = (view: AnnounceView): Announcement => ({
    id: view.id,
    name: view.name,
    paused: view.paused,
    channels: [...view.channels],
    message: view.message,
    card: {...view.card, fields: (view.card.fields || []).map((field) => ({...field}))},
    notify: view.notify || '',
    schedule: {...view.schedule, weekdays: [...(view.schedule.weekdays || [])]},
    removePrevious: view.removePrevious,
    pinNewest: view.pinNewest,
    ntfy: Boolean(view.ntfy),
});

export const AdminAnnouncements: React.FC<Props> = ({id, label, disabled, config}) => {
    const [list, setList] = React.useState<AnnounceList | null>(null);
    const [loadError, setLoadError] = React.useState('');
    const [busy, setBusy] = React.useState('');
    const [note, setNote] = React.useState('');
    const [error, setError] = React.useState('');
    const [editing, setEditing] = React.useState<Editing | null>(null);
    const [history, setHistory] = React.useState<History | null>(null);
    const opener = React.useRef<HTMLButtonElement | null>(null);
    const {statusRef, focus} = useCardFocus();
    const confirm = useCardConfirm(() => {
        setNote('');
        setError('');
    });

    const settings = config?.PluginSettings?.Plugins?.[PLUGIN_ID];
    const botName = String(settings?.botdisplayname || '') || 'Matty';
    const savedOn = settings?.enableannouncements;

    const load = React.useCallback(() => {
        fetchAnnouncements().then((next) => {
            setList(next);
            setLoadError('');
        }).catch((reason: unknown) => {
            setLoadError(reason instanceof Error ? reason.message : String(reason));
        });
    }, []);

    React.useEffect(load, [load, savedOn]);

    const act = <T, >(key: string, work: () => Promise<T>, done: string | ((answer: T) => string)) => {
        setBusy(key);
        setNote('');
        setError('');
        work().then((answer) => {
            setNote(typeof done === 'string' ? done : done(answer));
            load();
        }).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => setBusy(''));
    };

    const closeEditor = (saved?: AnnounceSaved) => {
        setEditing(null);
        if (saved) {
            const warned = saved.warnings.length > 0 ? ` ${saved.warnings.join(' ')}` : '';
            const edited = saved.edited ? ` The last copy was changed in ${saved.edited === 1 ? 'one channel' : `${saved.edited} channels`}.` : '';
            setNote(`Saved “${saved.announcement.name}”.${edited}${warned}`);
            load();
        }
        window.setTimeout(() => (opener.current || statusRef.current)?.focus(), 0);
    };

    const showHistory = (view: AnnounceView) => {
        if (history?.id === view.id) {
            setHistory(null);
            return;
        }
        setBusy(`history:${view.id}`);
        fetchAnnouncementHistory(view.id).then((answer) => {
            setHistory({id: view.id, copies: answer.copies, names: answer.channelNames});
        }).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => setBusy(''));
    };

    if (list === null) {
        return (
            <AdminCard
                id={id}
                label={label}
                focus={focus}
            >
                <AdminHead instant={true}>{loadError === '' ? 'Loading…' : 'The announcements could not be loaded.'}</AdminHead>
                <AdminStatus
                    ref={statusRef}
                    note=''
                    error={loadError}
                />
            </AdminCard>
        );
    }

    const zone = list.zone || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const off = Boolean(disabled) || editing !== null;
    const waiting = busy !== '';
    const count = list.announcements.length;

    const openNew = (event: React.MouseEvent<HTMLButtonElement>) => {
        opener.current = event.currentTarget;
        setEditing({draft: blankAnnouncement(zone, todayIn(zone, new Date())), names: {}, hasCopies: false});
    };

    return (
        <AdminCard
            id={id}
            label={label}
            focus={focus}
        >
            <AdminHead instant={true}>{count === 0 ? 'No announcements yet.' : `${count} ${count === 1 ? 'announcement' : 'announcements'}.`}</AdminHead>
            {list.on ? null : (
                <p
                    className='vntv-admin-callout'
                    data-tone='warning'
                >{'Post announcements is off, so nothing is posted. Tests still go to your own messages.'}</p>
            )}
            <div className='vntv-admin-actions'>
                <AdminPill
                    tone='primary'
                    off={off || count >= 100}
                    waiting={waiting}
                    onPress={openNew}
                >{'New announcement'}</AdminPill>
            </div>

            {count > 0 ? (
                <ul className='vntv-admin-list'>
                    {list.announcements.map((view) => {
                        const channels = view.channels.map((channelId) => view.channelNames[channelId] || 'a channel that can’t be found').join(', ');
                        let state = view.next ? `Next: ${whenWords(view.next, view.schedule.zone)}.` : '';
                        if (view.finished) {
                            state = 'Finished: it has no time left to post.';
                        }
                        if (view.paused) {
                            state = 'Paused.';
                        }
                        const picture = view.card.thumb || view.card.authorIcon || '';

                        return (
                            <li
                                key={view.id}
                                className='vntv-admin-row'
                                data-align='top'
                            >
                                <span className='vntv-admin-thumb'>
                                    {picture ? (
                                        <img
                                            className='vntv-admin-thumb-image'
                                            src={picture}
                                            alt=''
                                        />
                                    ) : null}
                                </span>
                                <div className='vntv-admin-row-main'>
                                    <p className='vntv-admin-row-title'>{view.name}</p>
                                    {view.readyMade ? (
                                        <p className='vntv-admin-row-meta'>{READY_MADE}</p>
                                    ) : null}
                                    <p className='vntv-admin-row-meta'>{`${scheduleWords(view.schedule)}. In ${channels}.`}</p>
                                    <p className='vntv-admin-row-meta'>{state}</p>
                                    {view.last ? (
                                        <p className='vntv-admin-row-meta'>{`Last: ${copyWords(view.last, view.last.channel ? view.channelNames[view.last.channel] || '' : '', view.schedule.zone)}`}</p>
                                    ) : null}
                                    {history?.id === view.id ? (
                                        <ol
                                            className='vntv-announce-history'
                                            aria-label={`History of ${view.name}`}
                                        >
                                            {history.copies.length === 0 ? (
                                                <li>{'Nothing posted yet.'}</li>
                                            ) : history.copies.map((copy, index) => (
                                                <li key={index}>{copyWords(copy, copy.channel ? history.names[copy.channel] || '' : '', view.schedule.zone)}</li>
                                            ))}
                                        </ol>
                                    ) : null}
                                    <div className='vntv-admin-actions'>
                                        <AdminPill
                                            off={off}
                                            waiting={waiting}
                                            onPress={(event) => {
                                                opener.current = event.currentTarget;
                                                setEditing({draft: plain(view), names: view.channelNames, hasCopies: Boolean(view.last)});
                                            }}
                                        >{'Edit'}</AdminPill>
                                        <AdminPill
                                            off={off || count >= 100}
                                            waiting={waiting}
                                            onPress={(event) => {
                                                opener.current = event.currentTarget;
                                                setEditing({draft: duplicateOf(plain(view)), names: view.channelNames, hasCopies: false});
                                            }}
                                        >{'Duplicate'}</AdminPill>
                                        <AdminPill
                                            off={off}
                                            waiting={waiting}
                                            working={busy === `pause:${view.id}`}
                                            onPress={() => act(`pause:${view.id}`, () => pauseAnnouncement(view.id, !view.paused),
                                                (answer) => pauseWords(view.name, answer.announcement))}
                                        >{view.paused ? 'Resume' : 'Pause'}</AdminPill>
                                        <AdminPill
                                            off={off || !list.on}
                                            waiting={waiting}
                                            working={busy === `now:${view.id}`}
                                            workingWords='Posting…'
                                            confirms={true}
                                            armed={confirm.armed === `now:${view.id}`}
                                            onPress={(event) => {
                                                if (confirm.press(`now:${view.id}`, 'Press Post now again to post it now in every channel it goes to.', event)) {
                                                    act(`now:${view.id}`, () => postAnnouncementNow(view.id), (answer) => postNowWords(view.name, answer.copies));
                                                }
                                            }}
                                        >{'Post now'}</AdminPill>
                                        <AdminPill
                                            off={off}
                                            waiting={waiting}
                                            pressed={history?.id === view.id}
                                            onPress={() => showHistory(view)}
                                        >{'History'}</AdminPill>
                                        <AdminPill
                                            tone='danger'
                                            off={off}
                                            waiting={waiting}
                                            working={busy === `delete:${view.id}`}
                                            confirms={true}
                                            armed={confirm.armed === `delete:${view.id}`}
                                            onPress={(event) => {
                                                if (confirm.press(`delete:${view.id}`, 'Press Delete again to delete it. Copies already posted stay, and keep their pictures while they stand.', event)) {
                                                    act(`delete:${view.id}`, () => deleteAnnouncement(view.id), `Deleted “${view.name}”.`);
                                                }
                                            }}
                                        >{'Delete'}</AdminPill>
                                    </div>
                                </div>
                            </li>
                        );
                    })}
                </ul>
            ) : null}

            <AdminStatus
                ref={statusRef}
                note={confirm.hint || note}
                error={error}
            />

            {editing ? (
                <AnnounceEditor
                    initial={editing.draft}
                    names={editing.names}
                    hasCopies={editing.hasCopies}
                    botName={botName}
                    ntfy={Boolean(settings ? settings.enablentfy : list.ntfy)}
                    onClose={closeEditor}
                />
            ) : null}
        </AdminCard>
    );
};

import React from 'react';

import {confirmHistory, countHistory, downloadHistoryRuns, fetchHistory, pauseHistory} from '../client';
import {historyBusy, historyCanConfirm, historyCardLines, historyConfirmedNote, historyConfirmHint, historyCountingNote, historyHead, historyNote, historyNoteAfterSave, historyPauseNote, historyRunLine, historySavedKey} from '../historyAdmin';
import type {HistoryStatus} from '../historyAdmin';
import {PLUGIN_ID} from '../manifest';

import {AdminCard, AdminHead, AdminPill, AdminStatus, useCardConfirm, useCardFocus} from './adminParts';

// History cleanup's card, in System Console > Plugins > Matty > History
// cleanup: what the settings as saved would delete, Count, Confirm, Pause and
// the run log. Every word comes from historyAdmin.ts, from what the server
// sends; the server decides what goes and when.
//
// Count and Pause act at once, as the other cards' buttons do; Confirm waits
// for a second press (useCardConfirm), since what it lets start cannot be
// undone. It edits no config value, so it takes no value prop and never calls
// onChange. It reads the server's view again whenever the saved cleanup
// settings in config change, so a Save shows at once, and then drops the note
// after Confirm, Pause or Resume, which told how things stood before the save.

type Props = {
    id?: string;
    label?: string;
    disabled?: boolean;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

type Busy = '' | 'count' | 'confirm' | 'pause' | 'download';

// How often the card looks again by itself while a count or a run is under
// way.
const LOOK_AGAIN_MS = 3000;

export const AdminHistory: React.FC<Props> = ({id, label, disabled, config}) => {
    const [status, setStatus] = React.useState<HistoryStatus | null>(null);
    const [loadError, setLoadError] = React.useState('');
    const [busy, setBusy] = React.useState<Busy>('');
    const [note, setNote] = React.useState('');
    const [error, setError] = React.useState('');
    const {statusRef, focus} = useCardFocus();
    const confirm = useCardConfirm(() => {
        setNote('');
        setError('');
    });

    // Only the newest answer is used: a look the card made by itself and one
    // a press brought back can cross.
    const latest = React.useRef(0);
    const take = React.useCallback((next: HistoryStatus) => {
        latest.current++;
        setStatus(next);
        setLoadError('');
    }, []);
    const load = React.useCallback(() => {
        const ticket = ++latest.current;
        fetchHistory().then((next) => {
            if (ticket === latest.current) {
                setStatus(next);
                setLoadError('');
            }
        }).catch((reason: unknown) => {
            if (ticket === latest.current) {
                setLoadError(reason instanceof Error ? reason.message : String(reason));
            }
        });
    }, []);

    const saved = historySavedKey(config?.PluginSettings?.Plugins?.[PLUGIN_ID]);
    React.useEffect(() => {
        load();
        setNote(historyNoteAfterSave);

        return () => {
            latest.current++;
        };
    }, [load, saved]);

    const looking = status !== null && historyBusy(status);
    React.useEffect(() => {
        if (!looking) {
            return undefined;
        }
        const timer = window.setInterval(load, LOOK_AGAIN_MS);

        return () => window.clearInterval(timer);
    }, [looking, load]);

    const act = (what: Busy, run: () => Promise<HistoryStatus | void>, done: string | ((next: HistoryStatus) => string)) => {
        setBusy(what);
        setNote('');
        setError('');
        run().then((next) => {
            if (next) {
                take(next);
            }
            setNote(typeof done === 'function' ? (next ? done(next) : '') : done);
        }).catch((reason: unknown) => {
            setError(reason instanceof Error ? reason.message : String(reason));
        }).finally(() => {
            setBusy('');
        });
    };

    const onConfirm = (event: React.MouseEvent<HTMLButtonElement>) => {
        if (!status || !status.count || !confirm.press('confirm', historyConfirmHint(status), event)) {
            return;
        }
        const startedAt = status.count.startedAt;
        act('confirm', () => confirmHistory(startedAt), historyConfirmedNote);
    };

    const lines = status ? historyCardLines(status) : [];
    const runs = status ? status.runs : [];

    let head = 'Reading…';
    if (status) {
        head = historyHead(status);
    } else if (loadError !== '') {
        head = 'History cleanup could not be read.';
    }

    return (
        <AdminCard
            id={id}
            label={label}
            focus={focus}
        >
            <AdminHead instant={true}>{head}</AdminHead>
            {lines.map((line, index) => {
                const key = `${index}-${line.text}`;

                // A warning or a problem stands out in the console's tinted
                // block; the rest are lines of the card.
                if (line.tone === 'warning' || line.tone === 'error') {
                    return (
                        <div
                            key={key}
                            className='vntv-admin-callout'
                            data-tone={line.tone}
                        >
                            <p className='vntv-admin-line'>{line.text}</p>
                        </div>
                    );
                }

                return (
                    <p
                        key={key}
                        className={line.tone === 'quiet' ? 'vntv-admin-line vntv-admin-quiet' : 'vntv-admin-line'}
                    >{line.text}</p>
                );
            })}

            <div className='vntv-admin-actions'>
                <AdminPill
                    tone='primary'
                    off={disabled || !status || !status.on || Boolean(status.databaseProblem) || status.count?.state === 'counting'}
                    waiting={busy !== ''}
                    working={busy === 'count'}
                    workingWords='Counting…'
                    onPress={() => act('count', countHistory, historyCountingNote)}
                >{'Count'}</AdminPill>
                <AdminPill
                    tone='danger'
                    off={disabled || !status || !historyCanConfirm(status)}
                    waiting={busy !== ''}
                    working={busy === 'confirm'}
                    workingWords='Confirming…'
                    confirms={true}
                    armed={confirm.armed === 'confirm'}
                    onPress={onConfirm}
                >{'Confirm'}</AdminPill>
                <AdminPill
                    off={disabled || !status}
                    waiting={busy !== ''}
                    working={busy === 'pause'}
                    workingWords={status?.paused ? 'Resuming…' : 'Pausing…'}
                    onPress={() => {
                        const pausing = !status?.paused;
                        act('pause', () => pauseHistory(pausing), historyPauseNote);
                    }}
                >{status?.paused ? 'Resume' : 'Pause'}</AdminPill>
                <AdminPill
                    off={runs.length === 0}
                    waiting={busy !== ''}
                    working={busy === 'download'}
                    workingWords='Downloading…'
                    onPress={() => act('download', downloadHistoryRuns, 'Downloaded the run log.')}
                >{'Download run log'}</AdminPill>
                <AdminPill
                    waiting={busy !== ''}
                    onPress={() => {
                        setNote('');
                        setError('');
                        confirm.disarm();
                        load();
                    }}
                >{'Refresh'}</AdminPill>
            </div>

            {runs.length === 0 ? null : (
                <>
                    <p className='vntv-admin-line vntv-admin-quiet'>{'The last runs:'}</p>
                    <ul className='vntv-admin-list'>
                        {runs.map((run) => (
                            <li
                                key={`${run.night}-${run.start}`}
                                className='vntv-admin-line'
                            >{historyRunLine(run)}</li>
                        ))}
                    </ul>
                </>
            )}

            <AdminStatus
                ref={statusRef}
                note={confirm.hint || historyNote(note, status)}
                error={error || loadError}
            />
        </AdminCard>
    );
};

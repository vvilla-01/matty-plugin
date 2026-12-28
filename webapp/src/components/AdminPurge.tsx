import React from 'react';

import {fetchPurge} from '../client';
import {PLUGIN_ID} from '../manifest';
import {purgeHead, purgeLines, purgeRunFailed, purgeRunLine, purgeSavedKey} from '../purgeAdmin';
import type {PurgeStatus} from '../purgeAdmin';

import {AdminCard, AdminHead, AdminPill, AdminStatus} from './adminParts';

// The card of System Console > Plugins > Matty > Database cleanup: what waits
// with the settings as saved, also while it is switched off, and what the last
// runs removed. Every word comes from purgeAdmin.ts, from what the server
// sends.
//
// It only reads. It edits no config value, so it takes no value prop and
// never calls onChange, and it reads the server's view again whenever the
// saved settings in config change, so a Save shows at once.

type Props = {
    id?: string;
    label?: string;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

export const AdminPurge: React.FC<Props> = ({id, label, config}) => {
    const [status, setStatus] = React.useState<PurgeStatus | null>(null);
    const [error, setError] = React.useState('');
    const [busy, setBusy] = React.useState(false);

    // Only the newest answer is used.
    const latest = React.useRef(0);
    const load = React.useCallback(() => {
        const ticket = ++latest.current;
        setBusy(true);
        fetchPurge().then((next) => {
            if (ticket === latest.current) {
                setStatus(next);
                setError('');
                setBusy(false);
            }
        }).catch((reason: unknown) => {
            if (ticket === latest.current) {
                setError(reason instanceof Error ? reason.message : String(reason));
                setBusy(false);
            }
        });
    }, []);

    // What was read under other settings says nothing of these.
    const saved = purgeSavedKey(config?.PluginSettings?.Plugins?.[PLUGIN_ID]);
    React.useEffect(() => {
        setStatus(null);
        load();

        return () => {
            latest.current++;
        };
    }, [load, saved]);

    let head = 'Reading…';
    if (status) {
        head = purgeHead(status);
    } else if (error !== '') {
        head = 'What is removed could not be read.';
    }

    return (
        <AdminCard
            id={id}
            label={label}
        >
            <AdminHead>{head}</AdminHead>
            {(status ? purgeLines(status) : []).map((line) => (line.tone === 'warning' || line.tone === 'error' ? (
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

            {status && status.runs.length > 0 ? (
                <>
                    <p className='vntv-admin-line vntv-admin-quiet'>{'Last runs:'}</p>
                    <ul className='vntv-admin-list'>
                        {status.runs.map((run) => (
                            <li
                                key={run.start}
                                className='vntv-admin-line'
                            >
                                {purgeRunLine(run)}
                                {purgeRunFailed(run) && run.errors ? (
                                    <details>
                                        <summary>{'Why'}</summary>
                                        {run.errors.map((reason, i) => (
                                            <p
                                                key={`${i}-${reason}`}
                                                className='vntv-admin-line vntv-admin-quiet'
                                            >{reason}</p>
                                        ))}
                                    </details>
                                ) : null}
                            </li>
                        ))}
                    </ul>
                </>
            ) : null}

            <div className='vntv-admin-actions'>
                <AdminPill
                    waiting={busy}
                    working={busy && status !== null}
                    workingWords='Reading…'
                    onPress={load}
                >{'Refresh'}</AdminPill>
            </div>

            <AdminStatus
                note=''
                error={error}
            />
        </AdminCard>
    );
};

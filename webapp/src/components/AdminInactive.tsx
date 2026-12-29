import React from 'react';

import {fetchInactive} from '../client';
import {inactiveHead, inactiveLines, inactiveLogLine, inactiveLogs, inactiveNextLine, inactiveNextTitle, inactiveSavedKey} from '../inactiveAdmin';
import type {InactiveStatus} from '../inactiveAdmin';
import {PLUGIN_ID} from '../manifest';

import {AdminCard, AdminHead, AdminPill, AdminStatus} from './adminParts';

// The card of System Console > Plugins > Matty > Inactive accounts: who is
// next with the settings as saved, also while it is switched off, and what was
// done last. Every word comes from inactiveAdmin.ts, from what the server sends.
//
// It only reads. It edits no config value, so it takes no value prop and
// never calls onChange, and it reads the server's view again whenever the
// saved settings in config change, so a Save shows at once.

type Props = {
    id?: string;
    label?: string;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

export const AdminInactive: React.FC<Props> = ({id, label, config}) => {
    const [status, setStatus] = React.useState<InactiveStatus | null>(null);
    const [error, setError] = React.useState('');
    const [busy, setBusy] = React.useState(false);

    // Only the newest answer is used.
    const latest = React.useRef(0);
    const load = React.useCallback(() => {
        const ticket = ++latest.current;
        setBusy(true);
        fetchInactive().then((next) => {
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

    const saved = inactiveSavedKey(config?.PluginSettings?.Plugins?.[PLUGIN_ID]);
    React.useEffect(() => {
        load();

        return () => {
            latest.current++;
        };
    }, [load, saved]);

    let head = 'Reading…';
    if (status) {
        head = inactiveHead(status);
    } else if (error !== '') {
        head = 'Inactive accounts could not be read.';
    }

    return (
        <AdminCard
            id={id}
            label={label}
        >
            <AdminHead>{head}</AdminHead>
            {(status ? inactiveLines(status) : []).map((line) => (line.tone === 'warning' || line.tone === 'error' ? (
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

            {status && status.next.length > 0 ? (
                <>
                    <p className='vntv-admin-line vntv-admin-quiet'>{inactiveNextTitle(status)}</p>
                    <ul className='vntv-admin-list'>
                        {status.next.map((next) => (
                            <li
                                key={next.userId}
                                className='vntv-admin-line'
                            >{inactiveNextLine(next, status)}</li>
                        ))}
                    </ul>
                </>
            ) : null}

            {status ? inactiveLogs(status).map(({title, entries}) => (
                <React.Fragment key={title}>
                    <p className='vntv-admin-line vntv-admin-quiet'>{title}</p>
                    <ul className='vntv-admin-list'>
                        {entries.map((entry) => (
                            <li
                                key={`${entry.at}-${entry.userId}`}
                                className='vntv-admin-line'
                            >{inactiveLogLine(entry, status)}</li>
                        ))}
                    </ul>
                </React.Fragment>
            )) : null}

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

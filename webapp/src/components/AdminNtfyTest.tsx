import React from 'react';

import {testNtfy} from '../client';
import {useUnsaved} from '../console/store';
import {ntfyWasTested} from '../ntfyAdmin';
import type {NtfyTested} from '../ntfyAdmin';

import {AdminCard, AdminPill, AdminStatus} from './adminParts';
import type {AdminCardProps} from './adminParts';

// System Console > Plugins > Matty > ntfy > Test these settings: sends a test
// to each topic with what is on the page, saved or not, and says what came of
// it, in the server's words.
//
// It edits no setting, so it takes no value prop and never calls onChange.

export const AdminNtfyTest: React.FC<AdminCardProps> = ({id, label, disabled}) => {
    const changes = useUnsaved('ntfy');
    const [busy, setBusy] = React.useState(false);

    // What came of the last test. Once anything on the page is edited or saved it
    // says nothing of what is there any more, and it does not come back with the
    // same changes either: none before an edit and none after its save are not
    // the same settings. That goes for an answer that comes late too.
    const [tested, setTested] = React.useState<NtfyTested>({});
    const page = React.useRef(0);
    const now = JSON.stringify(changes);
    React.useEffect(() => {
        page.current++;
        setTested({});
    }, [now]);

    const test = () => {
        const sent = page.current;
        const say = (answer: NtfyTested) => {
            if (page.current === sent) {
                setTested(answer);
            }
        };
        setBusy(true);
        setTested({});
        testNtfy(changes).then((answer) => {
            say(answer);
            ntfyWasTested();
        }).catch((reason: unknown) => {
            say({failed: reason instanceof Error ? reason.message : String(reason)});
        }).then(() => setBusy(false));
    };

    return (
        <AdminCard
            id={id}
            label={label}
        >
            <div className='vntv-admin-actions'>
                <AdminPill
                    tone='primary'
                    off={disabled}
                    waiting={busy}
                    working={busy}
                    workingWords='Sending…'
                    onPress={test}
                >{'Send a test'}</AdminPill>
            </div>
            <AdminStatus
                note={tested.done || ''}
                error={tested.failed || ''}
            />
        </AdminCard>
    );
};

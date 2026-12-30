import React from 'react';

import {testPublishKeys} from '../client';
import {useUnsaved} from '../console/store';
import type {NtfyTested} from '../ntfyAdmin';

import {AdminCard, AdminPill, AdminStatus} from './adminParts';
import type {AdminCardProps} from './adminParts';

// System Console > Plugins > Matty > Broadcast Box > Test the admin token:
// whether Broadcast Box takes it, with what is on the page, saved or not, in
// the server's words. It changes nothing on Broadcast Box.
//
// It edits no setting, so it takes no value prop and never calls onChange.

export const AdminPublishKeysTest: React.FC<AdminCardProps> = ({id, label, disabled}) => {
    const changes = useUnsaved('origin');
    const [busy, setBusy] = React.useState(false);

    // What came of the last check, until anything on the page is edited or
    // saved, and never of one the page has moved on from (AdminNtfyTest.tsx).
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
        testPublishKeys(changes).then(say, (reason: unknown) => {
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
                    workingWords='Checking…'
                    onPress={test}
                >{'Check it'}</AdminPill>
            </div>
            <AdminStatus
                note={tested.done || ''}
                error={tested.failed || ''}
            />
        </AdminCard>
    );
};

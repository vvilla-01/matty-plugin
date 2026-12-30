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

    // What came of the last test, and of which changes: once they are others,
    // saved among them, it says nothing of what is on the page any more.
    const [last, setLast] = React.useState<{of: string; tested: NtfyTested} | null>(null);
    const now = JSON.stringify(changes);
    const tested: NtfyTested = !busy && last && last.of === now ? last.tested : {};

    const test = () => {
        setBusy(true);
        testNtfy(changes).then((answer) => {
            setLast({of: now, tested: answer});
            ntfyWasTested();
        }).catch((reason: unknown) => {
            setLast({of: now, tested: {failed: reason instanceof Error ? reason.message : String(reason)}});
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

import React from 'react';

import {fetchAdminPictures} from '../client';
import type {AdminPictures} from '../client';
import {pictureHead, pictureLines} from '../pictureAdmin';
import {shortStamp, viewerZone} from '../time';

import {AdminCard, AdminHead, AdminPill, AdminStatus, useCardFocus} from './adminParts';
import type {AdminCardProps} from './adminParts';

// System Console > Plugins > Matty, the PictureFormats setting
// (GET /api/v1/admin/pictures), under the switch Try AVIF for pictures: how
// much smaller the AVIF copies the server makes of live stills and clip
// pictures are, how long making them takes it, and how often they are sent,
// so that an admin can judge whether AVIF is worth it.
//
// Read-only: nothing here is saved, so it never calls onChange. The words
// are pictureAdmin.ts's, which build/check-pictures.mjs holds.
export const AdminPictureFormats: React.FC<AdminCardProps> = ({id, label}) => {
    const [view, setView] = React.useState<AdminPictures | null>(null);
    const [error, setError] = React.useState('');
    const [loading, setLoading] = React.useState(true);
    const {statusRef, focus} = useCardFocus();

    const alive = React.useRef(true);
    React.useEffect(() => {
        alive.current = true;

        return () => {
            alive.current = false;
        };
    }, []);

    const load = React.useCallback(() => {
        setLoading(true);
        setError('');

        fetchAdminPictures().then((answer) => {
            if (alive.current) {
                setView(answer);
            }
        }).catch((reason: unknown) => {
            if (alive.current) {
                setView(null);
                setError(reason instanceof Error ? reason.message : String(reason));
            }
        }).finally(() => {
            if (alive.current) {
                setLoading(false);
            }
        });
    }, []);

    React.useEffect(load, [load]);

    const zone = viewerZone();
    let head: React.ReactNode;
    if (view === null) {
        head = loading ? 'Loading…' : 'How the AVIF test goes could not be loaded.';
    } else {
        head = pictureHead(view, (at) => shortStamp(at, zone));
    }

    return (
        <AdminCard
            id={id}
            label={label}
            focus={focus}
        >
            <AdminHead>{head}</AdminHead>
            {(view ? pictureLines(view) : []).map((line) => (
                <p
                    key={line.text}
                    className={line.tone === 'error' ? 'vntv-admin-line vntv-notice-error' : `vntv-admin-line${line.tone === 'quiet' ? ' vntv-admin-quiet' : ''}`}
                >{line.text}</p>
            ))}

            <div className='vntv-admin-actions'>
                <AdminPill
                    waiting={loading}
                    onPress={load}
                >{'Refresh'}</AdminPill>
            </div>

            <AdminStatus
                ref={statusRef}
                note=''
                error={error}
            />
        </AdminCard>
    );
};

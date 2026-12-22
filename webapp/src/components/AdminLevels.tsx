import React from 'react';

import {changeLevels, exportLevels, fetchLevelsAdmin, importLevels} from '../client';
import {levelChip, xpWords} from '../levelsLogic';
import {PLUGIN_ID} from '../manifest';
import type {LevelsAdmin} from '../types';

import {AdminCard, AdminHead, AdminPill, AdminStatus, useCardConfirm, useCardFocus} from './adminParts';
import type {AdminCardProps} from './adminParts';

// System Console > Plugins > Matty > Levels, the LevelsAdmin setting: how
// many people have XP and the top ten; setting or resetting one person's XP
// by username, and everybody's; and Export and Import of everybody's XP
// (contract/README.md, "Levels"). It acts at once, through the admin routes,
// and works whatever the switch says, so XP can be looked after while levels
// are off. Every sentence after an action, and every refusal, is the
// server's. The card is read again when the saved "Let people earn levels
// by chatting" changes, so it says at once whether levels are on.

type Busy = '' | 'set' | 'reset' | 'resetAll' | 'export' | 'import';

const errorText = (reason: unknown): string => (reason instanceof Error ? reason.message : String(reason));

// What the head says.
export function levelsHead(card: LevelsAdmin): string {
    if (card.people === 0) {
        return 'Nobody has XP yet.';
    }

    return `${card.people === 1 ? '1 person has' : `${card.people} people have`} XP: ${xpWords(card.xp)} in all.`;
}

type Props = AdminCardProps & {
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
};

export const AdminLevels: React.FC<Props> = ({id, label, disabled, config}) => {
    const [card, setCard] = React.useState<LevelsAdmin | null>(null);
    const [loadError, setLoadError] = React.useState('');
    const [busy, setBusy] = React.useState<Busy>('');
    const [note, setNote] = React.useState('');
    const [failed, setFailed] = React.useState('');
    const [username, setUsername] = React.useState('');
    const [xp, setXP] = React.useState('');
    const picker = React.useRef<HTMLInputElement>(null);
    const {statusRef, focus} = useCardFocus();
    const confirm = useCardConfirm(() => {
        setNote('');
        setFailed('');
    });

    const savedOn = config?.PluginSettings?.Plugins?.[PLUGIN_ID]?.enablelevels;

    const load = React.useCallback(() => {
        fetchLevelsAdmin().then((next) => {
            setCard(next);
            setLoadError('');
        }).catch((reason: unknown) => {
            setLoadError(errorText(reason));
        });
    }, []);

    React.useEffect(load, [load, savedOn]);

    const waiting = busy !== '';

    const run = (as: Busy, work: () => Promise<LevelsAdmin>) => {
        setBusy(as);
        setNote('');
        setFailed('');
        confirm.disarm();
        work().then((next) => {
            setCard(next);
            setNote(next.message || '');
        }).catch((reason: unknown) => {
            setFailed(errorText(reason));
        }).finally(() => setBusy(''));
    };

    const who = username.trim().replace(/^@/, '');

    const set = () => {
        if (waiting || disabled) {
            return;
        }
        if (who === '') {
            setNote('');
            setFailed('Say whose XP to set.');

            return;
        }
        run('set', () => changeLevels({action: 'set', username: who, xp: Number(xp.trim() || 'NaN')}));
    };

    const reset = (event: {detail: number}) => {
        if (waiting || disabled) {
            return;
        }
        if (who === '') {
            setNote('');
            setFailed('Say whose XP to reset.');

            return;
        }
        if (!confirm.press('reset', `Click again to take all of @${who}'s XP away.`, event)) {
            return;
        }
        run('reset', () => changeLevels({action: 'reset', username: who}));
    };

    const resetAll = (event: {detail: number}) => {
        if (waiting || disabled || !confirm.press('resetAll', 'Click again to take everybody\'s XP away. Export first to keep a copy.', event)) {
            return;
        }
        run('resetAll', () => changeLevels({action: 'resetAll'}));
    };

    const save = () => {
        setBusy('export');
        setNote('');
        setFailed('');
        exportLevels().catch((reason: unknown) => setFailed(errorText(reason))).finally(() => setBusy(''));
    };

    const bringIn = (file?: File) => {
        if (!file) {
            return;
        }
        run('import', () => file.text().then(importLevels));
    };

    if (loadError !== '' || !card) {
        return (
            <AdminCard
                id={id}
                label={label}
                focus={focus}
            >
                <AdminHead instant={true}>{loadError === '' ? 'Loading…' : 'The levels could not be read just now.'}</AdminHead>
                {loadError === '' ? null : (
                    <div className='vntv-admin-actions'>
                        <AdminPill onPress={load}>{'Refresh'}</AdminPill>
                    </div>
                )}
                <AdminStatus
                    ref={statusRef}
                    note=''
                    error={loadError}
                />
            </AdminCard>
        );
    }

    return (
        <AdminCard
            id={id}
            label={label}
            focus={focus}
        >
            <AdminHead instant={true}>{levelsHead(card)}</AdminHead>

            {card.enabled ? null : (
                <p className='vntv-admin-line vntv-admin-quiet'>
                    {'Levels are off: nobody earns XP and no level shows. The XP is kept.'}
                </p>
            )}

            {card.top.length > 0 && (
                <ol className='vntv-admin-list vntv-levels-top'>
                    {card.top.map((leader) => (
                        <li
                            key={leader.userId}
                            className='vntv-admin-row'
                        >
                            <span className='vntv-admin-row-main'>
                                <span className='vntv-admin-row-title'>
                                    <span className='vntv-levels-rank'>{leader.rank}</span>
                                    <span className='vntv-admin-row-name'>{leader.title}</span>
                                    <span className='vntv-level-chip'>{levelChip(leader.level)}</span>
                                </span>
                                <span className='vntv-admin-row-meta'>
                                    {[leader.username ? `@${leader.username}` : '', xpWords(leader.xp)].filter(Boolean).join(' · ')}
                                </span>
                            </span>
                        </li>
                    ))}
                </ol>
            )}

            <div className='vntv-levels-entry'>
                <label
                    className='vntv-sr-only'
                    htmlFor={`${id || 'levels'}-username`}
                >{'Username'}</label>
                <input
                    id={`${id || 'levels'}-username`}
                    className='vntv-input'
                    type='text'
                    placeholder='username'
                    autoComplete='off'
                    spellCheck={false}
                    value={username}
                    disabled={disabled}
                    onChange={(event) => {
                        setUsername(event.target.value);
                        confirm.disarm();
                    }}
                />
                <label
                    className='vntv-sr-only'
                    htmlFor={`${id || 'levels'}-xp`}
                >{'XP'}</label>
                <input
                    id={`${id || 'levels'}-xp`}
                    className='vntv-input vntv-levels-xp'
                    type='number'
                    min={0}
                    step={1}
                    placeholder='XP'
                    value={xp}
                    disabled={disabled}
                    onChange={(event) => setXP(event.target.value)}
                    onKeyDown={(event) => {
                        if (event.key === 'Enter') {
                            event.preventDefault();
                            set();
                        }
                    }}
                />
                <AdminPill
                    tone='primary'
                    off={disabled}
                    waiting={waiting}
                    working={busy === 'set'}
                    workingWords='Saving…'
                    title='Give this person exactly this much XP'
                    onPress={set}
                >{'Set'}</AdminPill>
                <AdminPill
                    off={disabled}
                    waiting={waiting}
                    working={busy === 'reset'}
                    workingWords='Resetting…'
                    confirms={true}
                    armed={confirm.armed === 'reset'}
                    title='Take all of this person’s XP away'
                    onPress={reset}
                >{'Reset'}</AdminPill>
            </div>

            <div className='vntv-admin-actions'>
                <AdminPill
                    waiting={waiting}
                    working={busy === 'export'}
                    workingWords='Exporting…'
                    title='Download everybody’s XP as JSON'
                    onPress={save}
                >{'Export'}</AdminPill>
                <AdminPill
                    off={disabled}
                    waiting={waiting}
                    working={busy === 'import'}
                    workingWords='Importing…'
                    title='Take an exported file back in, keeping the larger XP for each person'
                    onPress={() => picker.current?.click()}
                >{'Import…'}</AdminPill>
                <AdminPill
                    tone='danger'
                    off={disabled || card.people === 0}
                    waiting={waiting}
                    working={busy === 'resetAll'}
                    workingWords='Resetting…'
                    confirms={true}
                    armed={confirm.armed === 'resetAll'}
                    title='Take everybody’s XP away'
                    onPress={resetAll}
                >{'Reset everybody'}</AdminPill>
                <AdminPill
                    waiting={waiting}
                    onPress={load}
                >{'Refresh'}</AdminPill>
            </div>

            <input
                ref={picker}
                type='file'
                accept='application/json,.json'
                className='vntv-admin-file'
                tabIndex={-1}
                onChange={(event) => {
                    bringIn(event.target.files?.[0]);

                    // Cleared so choosing the same file twice still fires.
                    event.target.value = '';
                }}
            />

            <AdminStatus
                ref={statusRef}
                note={confirm.hint || note}
                error={failed}
            />
        </AdminCard>
    );
};

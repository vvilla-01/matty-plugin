import React from 'react';

import {ADMIN_SETTINGS} from '../adminSettings';

import {Control} from './controls';
import {Help} from './Help';
import {helpOf, valueOf} from './layout';
import type {SchemaSetting} from './layout';
import {isUnsaved} from './store';
import type {SettingProps} from './store';

// One setting: its name and the first line of its help on the left, its
// control on the right, or under them where it needs the width.

// A card that fails takes its row with it and nothing else: without this it
// would take the whole System Console.
class Guard extends React.Component<{children?: React.ReactNode}, {error: string}> {
    state = {error: ''};

    static getDerivedStateFromError(reason: unknown) {
        return {error: reason instanceof Error ? reason.message : String(reason)};
    }

    render() {
        if (this.state.error !== '') {
            return (
                <p
                    className='vntv-admin-line vntv-notice-error'
                    role='alert'
                >{`This part of the page failed: ${this.state.error}. Load the page again.`}</p>
            );
        }

        return this.props.children;
    }
}

export const nameOf = (setting: SchemaSetting): string => setting.display_name || setting.key;

const CARDS = new Map(ADMIN_SETTINGS.map((card) => [card.key, card.component]));

const WIDE = ['longtext', 'custom'];

type Props = {
    setting: SchemaSetting;
    props: SettingProps | undefined;

    // Off while the row is not in view. A row is not drawn before it first
    // is, so a card asks the server nothing until somebody looks at it; from
    // then on it stays, hidden, and keeps what was done in it.
    shown: boolean;

    // The switch its section waits for.
    master?: boolean;
    children?: React.ReactNode;
};

const RowBody: React.FC<Props> = ({setting, props, shown, master, children}) => {
    const name = nameOf(setting);
    const {lead, rest} = helpOf(setting.help_text);
    const label = `matty-setting-${setting.key}`;
    const help = lead === '' ? undefined : `${label}-help`;

    let kind = setting.type === 'bool' ? 'switch' : 'line';
    if (WIDE.includes(setting.type)) {
        kind = 'wide';
    }

    let control: React.ReactNode = null;
    if (props && setting.type === 'custom') {
        const Card = CARDS.get(setting.key.toLowerCase());
        control = Card ? (
            <Card
                {...props}
                label={name}
                disabled={props.disabled || props.setByEnv}
            />
        ) : null;
    } else if (props) {
        control = (
            <Control
                setting={setting}
                props={props}
                value={valueOf(setting, props.value)}
                off={Boolean(props.disabled || props.setByEnv)}
                labelId={label}
                helpId={help}
            />
        );
    }

    return (
        <div
            className='vntv-console-row'
            data-kind={kind}
            data-master={master ? 'true' : undefined}
            data-setting={setting.key}
            hidden={!shown}
        >
            <div className='vntv-console-words'>
                <div className='vntv-console-title'>
                    {setting.type === 'custom' ? (
                        <span
                            id={label}
                            className='vntv-console-name'
                        >{name}</span>
                    ) : (
                        <label
                            id={label}
                            className='vntv-console-name'
                            htmlFor={props?.id}
                        >{name}</label>
                    )}
                    {isUnsaved(setting, props) ? <span className='vntv-console-unsaved'>{'Not saved yet'}</span> : null}
                </div>
                <Help
                    id={help || label}
                    lead={lead}
                    rest={rest}
                    name={name}
                />
                {props?.setByEnv ? <p className='vntv-console-note'>{'Set by an environment variable on the server, so it cannot be changed here.'}</p> : null}
                {children}
            </div>
            <div className='vntv-console-control'>
                <Guard>{control}</Guard>
            </div>
        </div>
    );
};

export const Row: React.FC<Props> = (given) => {
    const seen = React.useRef(false);
    if (given.shown) {
        seen.current = true;
    }

    return seen.current ? <RowBody {...given}/> : null;
};

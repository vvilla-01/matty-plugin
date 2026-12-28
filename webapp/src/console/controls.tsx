import React from 'react';

import type {SchemaSetting} from './layout';
import {isUnsaved, savedValue} from './store';
import type {SettingProps} from './store';

// The controls of the settings page: a switch, a line, a number, a few lines,
// a choice and a secret. Each one is only the control; its name and help are
// the row's (Row.tsx), which it is tied to by their ids.

type ControlProps = {
    setting: SchemaSetting;
    props: SettingProps;
    value: unknown;
    off: boolean;
    labelId: string;
    helpId?: string;
};

type SwitchProps = {
    id?: string;
    on: boolean;
    off?: boolean;
    labelId: string;
    helpId?: string;
    onChange: (on: boolean) => void;
};

export const Switch: React.FC<SwitchProps> = ({id, on, off, labelId, helpId, onChange}) => (
    <button
        id={id}
        type='button'
        role='switch'
        className='vntv-console-switch'
        aria-checked={on}
        aria-labelledby={labelId}
        aria-describedby={helpId}
        disabled={off}
        onClick={() => onChange(!on)}
    >
        <span className='vntv-console-knob'/>
    </button>
);

const TextControl: React.FC<ControlProps> = ({setting, props, value, off, labelId, helpId}) => (
    <input
        id={props.id}
        className='vntv-input'
        type='text'
        dir='auto'
        spellCheck={false}
        autoComplete='off'
        aria-labelledby={labelId}
        aria-describedby={helpId}
        placeholder={setting.placeholder}
        value={String(value)}
        disabled={off}
        onChange={(event) => props.onChange(props.id, event.target.value)}
    />
);

// A number is kept as typed while it is typed. A box left empty is the
// default: that is what is stored from the moment it is empty, and what the
// box shows once it is left.
const NumberControl: React.FC<ControlProps> = ({setting, props, value, off, labelId, helpId}) => {
    const [typed, setTyped] = React.useState<string | null>(null);

    return (
        <input
            id={props.id}
            className='vntv-input vntv-console-number'
            type='number'
            step={1}
            aria-labelledby={labelId}
            aria-describedby={helpId}
            placeholder={setting.placeholder}
            value={typed === null ? String(value) : typed}
            disabled={off}
            onChange={(event) => {
                setTyped(event.target.value);
                const next = parseInt(event.target.value, 10);
                props.onChange(props.id, Number.isFinite(next) ? next : Number(setting.default ?? 0));
            }}
            onBlur={() => setTyped(null)}
        />
    );
};

const LinesControl: React.FC<ControlProps> = ({setting, props, value, off, labelId, helpId}) => (
    <textarea
        id={props.id}
        className='vntv-input vntv-console-lines'
        rows={Math.min(12, Math.max(3, String(value).split('\n').length + 1))}
        dir='auto'
        spellCheck={false}
        aria-labelledby={labelId}
        aria-describedby={helpId}
        placeholder={setting.placeholder}
        value={String(value)}
        disabled={off}
        onChange={(event) => props.onChange(props.id, event.target.value)}
    />
);

const ChoiceControl: React.FC<ControlProps> = ({setting, props, value, off, labelId, helpId}) => {
    const options = setting.options || [];
    const known = options.some((option) => option.value === value);

    return (
        <select
            id={props.id}
            className='vntv-select'
            aria-labelledby={labelId}
            aria-describedby={helpId}
            value={String(value)}
            disabled={off}
            onChange={(event) => props.onChange(props.id, event.target.value)}
        >
            {known ? null : <option value={String(value)}>{String(value)}</option>}
            {options.map((option) => (
                <option
                    key={option.value}
                    value={option.value}
                >{option.display_name}</option>
            ))}
        </select>
    );
};

// A secret that is saved cannot be read back, only replaced or removed, so
// it is said to be saved rather than shown as a row of asterisks that looks
// like something to edit.
const SecretControl: React.FC<ControlProps> = ({setting, props, value, off, labelId, helpId}) => {
    const saved = savedValue(setting, props);
    const unsaved = isUnsaved(setting, props);
    const [replacing, setReplacing] = React.useState(false);

    // Saved: the box is done with. Not when it was only emptied, to type
    // something else.
    const before = React.useRef(unsaved);
    const emptied = React.useRef(false);
    React.useEffect(() => {
        if (before.current && !unsaved && !emptied.current) {
            setReplacing(false);
        }
        before.current = unsaved;
    }, [unsaved]);

    let face: 'saved' | 'removed' | 'box' = 'box';
    if (!replacing && value !== '' && !unsaved) {
        face = 'saved';
    } else if (!replacing && value === '' && saved !== '') {
        face = 'removed';
    }

    // A button that was pressed is gone with what it changed: the focus goes
    // to what is there instead.
    const root = React.useRef<HTMLDivElement>(null);
    const pressed = React.useRef(false);
    React.useEffect(() => {
        if (pressed.current) {
            pressed.current = false;
            root.current?.querySelector<HTMLElement>('input, button')?.focus();
        }
    }, [face]);

    // Without the setting's id: the setting's name would become the button's.
    const pill = (words: string, press: () => void) => (
        <button
            type='button'
            className='vntv-pill'
            aria-describedby={labelId}
            disabled={off}
            onClick={() => {
                pressed.current = true;
                press();
            }}
        >{words}</button>
    );
    const keep = () => {
        setReplacing(false);
        props.onChange(props.id, saved);
    };

    if (face === 'saved') {
        return (
            <div
                ref={root}
                className='vntv-console-secret'
            >
                <span className='vntv-console-said'>{'Saved'}</span>
                {pill('Replace', () => setReplacing(true))}
                {pill('Remove', () => props.onChange(props.id, ''))}
            </div>
        );
    }
    if (face === 'removed') {
        return (
            <div
                ref={root}
                className='vntv-console-secret'
            >
                <span className='vntv-console-said'>{'Removed once you save'}</span>
                {pill('Keep it', keep)}
            </div>
        );
    }

    return (
        <div
            ref={root}
            className='vntv-console-secret'
        >
            <input
                id={props.id}
                className='vntv-input'
                type='password'
                autoComplete='new-password'
                aria-labelledby={labelId}
                aria-describedby={helpId}
                placeholder={setting.placeholder}
                value={unsaved ? String(value) : ''}
                disabled={off}

                // Emptied again, the saved one stays: Remove is what takes
                // it away.
                onChange={(event) => {
                    emptied.current = event.target.value === '';
                    props.onChange(props.id, emptied.current ? saved : event.target.value);
                }}
            />
            {saved === '' ? null : pill('Keep the saved one', keep)}
        </div>
    );
};

export const Control: React.FC<ControlProps> = (given) => {
    const {setting, props, value, off, labelId, helpId} = given;
    if (setting.type === 'bool') {
        return (
            <Switch
                id={props.id}
                on={value === true}
                off={off}
                labelId={labelId}
                helpId={helpId}
                onChange={(on) => props.onChange(props.id, on)}
            />
        );
    }
    if (setting.type === 'number') {
        return <NumberControl {...given}/>;
    }
    if (setting.type === 'dropdown') {
        return <ChoiceControl {...given}/>;
    }
    if (setting.type === 'longtext') {
        return <LinesControl {...given}/>;
    }

    return setting.secret ? <SecretControl {...given}/> : <TextControl {...given}/>;
};

import React from 'react';

import {fetchSecretsSaved} from '../client';
import {mattermostStore} from '../mattermost';
import {PLUGIN_ID} from '../manifest';

import type {SchemaSection, SchemaSetting} from './layout';
import {valueOf} from './layout';

// What Mattermost hands the settings page, gathered in one place.
//
// Mattermost draws a plugin's page as one long list: for each section of
// plugin.json it calls the component registered for that section, with an
// element for each of its settings, and each element carries the setting's
// value on the page, whether it can be changed, and the functions that change
// it. This plugin's page is one page over all of them, so every section's
// component only puts what it was handed in here (console/index.tsx), and the
// page (console/ConsolePage.tsx) reads it. The values, the Save button and
// what is saved stay Mattermost's.

type SaveAction = () => Promise<{error?: {message?: string}}>;

// The props Mattermost gives a plugin's own setting
// (admin_console/schema_admin_settings.tsx, buildCustomSetting), of what is
// used here.
export type SettingProps = {
    id: string;
    value?: unknown;
    disabled?: boolean;
    setByEnv?: boolean;
    config?: {PluginSettings?: {Plugins?: Record<string, Record<string, unknown> | undefined>}};
    onChange: (id: string, value: unknown) => void;
    setSaveNeeded?: () => void;
    registerSaveAction?: (action: SaveAction) => void;
    unRegisterSaveAction?: (action: SaveAction) => void;
};

const PROPS: Array<keyof SettingProps> = ['id', 'value', 'disabled', 'setByEnv', 'config', 'onChange', 'setSaveNeeded', 'registerSaveAction', 'unRegisterSaveAction'];

// By the setting's key as Mattermost writes it, lowercased.
type Settings = Readonly<Record<string, SettingProps>>;

let settings: Settings = {};
const bySection = new Map<string, string[]>();
const listeners = new Set<() => void>();

// Mattermost never sends a saved secret back, only this for it, and it sends
// this for a secret that is saved empty as well.
const MASK = '*'.repeat(32);

// Which secrets there is anything in, as the plugin's server last said.
let held: Record<string, boolean> = {};

// How often that was asked: only the newest question's answer counts.
let asked = 0;

const last = (id: string): string => id.slice(id.lastIndexOf('.') + 1);

function changed(next: Settings): void {
    settings = next;
    listeners.forEach((listener) => listener());
}

// What a section's component was handed, on every draw. An element that is
// not one of this plugin's settings has no such props, and is left out.
export function publish(section: string, elements: React.ReactNode): void {
    const next: Record<string, SettingProps> = {...settings};
    const keys: string[] = [];
    let same = true;

    React.Children.forEach(elements, (element) => {
        const given = React.isValidElement(element) ? element.props as Partial<SettingProps> : null;
        if (!given || typeof given.id !== 'string' || typeof given.onChange !== 'function') {
            return;
        }
        const key = last(given.id);
        keys.push(key);

        const before = settings[key];
        if (before && PROPS.every((name) => Object.is(before[name], given[name]))) {
            return;
        }
        next[key] = Object.fromEntries(PROPS.map((name) => [name, given[name]])) as unknown as SettingProps;
        same = false;
    });

    for (const key of bySection.get(section) || []) {
        if (!keys.includes(key)) {
            delete next[key];
            same = false;
        }
    }
    bySection.set(section, keys);

    if (!same) {
        changed(next);
    }
}

// The section's component went away: the page was left, or the plugin was
// switched off.
export function withdraw(section: string): void {
    const gone = bySection.get(section) || [];
    bySection.delete(section);
    if (bySection.size === 0) {
        held = {};
    }
    if (gone.length > 0) {
        changed(Object.fromEntries(Object.entries(settings).filter(([key]) => !gone.includes(key))));
    }
}

const subscribe = (listener: () => void): (() => void) => {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
};

export function useSettings(): Settings {
    return React.useSyncExternalStore(subscribe, () => settings);
}

// Asks the plugin which secrets are saved. Without an answer, every one
// Mattermost sends asterisks for is taken to be.
function askSecrets(): void {
    asked += 1;
    const question = asked;
    const learn = (answer: Record<string, boolean>) => {
        if (question === asked && bySection.size > 0) {
            held = answer;
            changed({...settings});
        }
    };
    fetchSecretsSaved().then(learn).catch(() => learn({}));
}

const AGAIN_MS = 2000;

// The same whenever the configuration changed, here or in another window:
// at once, and once more, as the plugin may be told of a change after the
// page is.
export function useSecrets(): void {
    const config = Object.values(settings)[0]?.config;
    const known = config !== undefined;
    React.useEffect(() => {
        if (!known) {
            return undefined;
        }
        askSecrets();
        const again = window.setTimeout(askSecrets, AGAIN_MS);

        return () => window.clearTimeout(again);
    }, [config, known]);
}

// ---- The words of plugin.json ----------------------------------------------

// The settings page's texts, choices and defaults, from Mattermost's own
// copy of plugin.json, which it reads the page from too
// (custom_plugin_settings/index.tsx).
export function sections(): SchemaSection[] {
    const state = mattermostStore()?.getState() as {
        entities?: {admin?: {plugins?: Record<string, {settings_schema?: {sections?: SchemaSection[]}} | undefined>}};
    } | undefined;

    return state?.entities?.admin?.plugins?.[PLUGIN_ID]?.settings_schema?.sections || [];
}

function worth(setting: SchemaSetting, value: unknown): unknown {
    const empty = setting.secret && value === MASK && held[setting.key.toLowerCase()] === false;

    return empty ? '' : valueOf(setting, value);
}

// What a setting is worth on the page now. A secret that is saved is a row
// of asterisks, and one that is not is empty.
export const shownValue = (setting: SchemaSetting, props: SettingProps | undefined): unknown => worth(setting, props?.value);

// The same in the configuration as last saved.
export function savedValue(setting: SchemaSetting, props: SettingProps): unknown {
    const plugins = props.config?.PluginSettings?.Plugins || {};

    return worth(setting, plugins[PLUGIN_ID]?.[setting.key.toLowerCase()]);
}

// The settings of a section that are not saved yet, by their key in
// plugin.json, as the plugin's own settings form takes them
// (PUT /admin/settings/form): a secret only when it was typed or removed.
export function useUnsaved(section: string): Record<string, unknown> {
    const now = useSettings();
    const known = sections().find((candidate) => candidate.key === section)?.settings || [];

    return Object.fromEntries(known.
        map((setting): [SchemaSetting, SettingProps | undefined] => [setting, now[setting.key.toLowerCase()]]).
        filter(([setting, props]) => isUnsaved(setting, props)).
        map(([setting, props]) => [setting.key, shownValue(setting, props)]));
}

// Whether what is on the page differs from what is saved.
export function isUnsaved(setting: SchemaSetting, props: SettingProps | undefined): boolean {
    if (!props || (setting.type === 'custom' && props.value === undefined)) {
        return false;
    }

    return shownValue(setting, props) !== savedValue(setting, props);
}

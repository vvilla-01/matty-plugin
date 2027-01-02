import React from 'react';

import {HelpLine} from './Help';
import {ADVANCED, CONDITIONS, FEATURES, MASTERS, OVERVIEW, TABS, firstSentence, isSet, missing, search, sectionsOf, tabOf, viewOf, wordsOf} from './layout';
import type {Feature, SchemaSection, SchemaSetting, Values} from './layout';
import {Row, nameOf} from './Row';
import {Switch} from './controls';
import {isUnsaved, sections as schemaSections, shownValue, useSecrets, useSettings} from './store';

// System Console > Plugins > Matty: every setting of plugin.json on tabs, a
// search over all of them, and an Overview with the switch of each feature.
// layout.ts says what is where; Mattermost keeps the values and saves them.

const START = 'BroadcastBoxURL';

// On <body> while the page is open. The stylesheet goes by it to take out the
// empty places of the sections the page is not drawn in.
const OPEN_CLASS = 'vntv-console-open';

// What the System Console's own Find settings holds, when it is what brought
// somebody here: the same search, then, over this page. Not when it is only
// the beginning of the plugin's name, or finds nothing here.
function sidebarSearch(schema: SchemaSection[]): string {
    const box = document.getElementById('adminSidebarFilter');
    const typed = box instanceof HTMLInputElement ? box.value.trim() : '';
    if (typed.length < 3 || ['matty', 'plugins'].some((name) => name.startsWith(typed.toLowerCase()))) {
        return '';
    }

    return search(schema, typed).size > 0 ? typed : '';
}

type Goal = {tab: string; section?: string; setting?: string};

// Where an address leads: /admin_console/plugins/plugin_ceo.villa.matty#voice
// to a tab, and one with a section's or a setting's key there.
function goalOf(hash: string, schema: SchemaSection[]): Goal {
    const name = hash.replace(/^#/, '').toLowerCase();
    if (TABS.some((tab) => tab.key === name)) {
        return {tab: name};
    }
    for (const section of schema) {
        const setting = section.settings.find((candidate) => candidate.key.toLowerCase() === name);
        if (setting || section.key === name) {
            return {tab: tabOf(section.key), section: section.key, setting: setting?.key};
        }
    }

    return {tab: OVERVIEW};
}

type NeedsProps = {feature: Feature | undefined; values: Values; settingOf: (key: string) => SchemaSetting | undefined; go: (setting: string) => void};

// What a feature that is on still waits for, each a way to it.
const Needs: React.FC<NeedsProps> = ({feature, values, settingOf, go}) => {
    const keys = missing(feature, values);
    if (keys.length === 0) {
        return null;
    }

    return (
        <p className='vntv-console-needs'>
            {'Still needs '}
            {keys.map((key, index) => {
                const setting = settingOf(key);

                return (
                    <React.Fragment key={key}>
                        {index === 0 ? '' : ', '}
                        <button
                            type='button'
                            className='vntv-console-link'
                            onClick={() => go(key)}
                        >{setting ? nameOf(setting) : key}</button>
                    </React.Fragment>
                );
            })}
        </p>
    );
};

export const ConsolePage: React.FC = () => {
    // Before the browser paints, so that the empty places are never seen.
    React.useLayoutEffect(() => {
        document.body.classList.add(OPEN_CLASS);

        return () => document.body.classList.remove(OPEN_CLASS);
    }, []);

    const settings = useSettings();
    useSecrets();
    const schema = schemaSections();
    const [goal, setGoal] = React.useState<Goal | null>(() => goalOf(window.location.hash, schema));
    const [tab, setTab] = React.useState(goal?.tab || OVERVIEW);
    const [query, setQuery] = React.useState(() => sidebarSearch(schema));

    // Sections shown whole although their switch is off, and the ones whose
    // Advanced settings are shown.
    const [opened, setOpened] = React.useState<string[]>(goal?.section ? [goal.section] : []);
    const [advanced, setAdvanced] = React.useState<string[]>(opened);
    const root = React.useRef<HTMLDivElement>(null);
    const tabs = React.useRef<HTMLDivElement>(null);

    const all = new Map<string, {setting: SchemaSetting; section: SchemaSection}>();
    for (const section of schema) {
        for (const setting of section.settings) {
            all.set(setting.key, {setting, section});
        }
    }
    const settingOf = (key: string) => all.get(key)?.setting;
    const propsOf = (key: string) => settings[key.toLowerCase()];
    const values: Values = (key) => {
        const setting = settingOf(key);

        return setting ? shownValue(setting, propsOf(key)) : undefined;
    };
    const unsaved = (section: SchemaSection) => section.settings.some((setting) => isUnsaved(setting, propsOf(setting.key)));

    const searching = wordsOf(query).length > 0;
    const known = schema.map((section) => section.key);
    const hits = search(schema, query);
    const count = [...hits.values()].reduce((sum, keys) => sum + keys.length, 0);

    // The address says where the page is, to load again or to send.
    const address = (name: string) => window.history.replaceState(window.history.state, '', `#${name.toLowerCase()}`);

    const show = (next: string) => {
        setQuery('');
        setTab(next);
        address(next);

        // The top of the tab, where the page was scrolled past it.
        const top = root.current?.getBoundingClientRect().top ?? 0;
        const frame = root.current?.closest('.admin-console__wrapper')?.getBoundingClientRect().top ?? 0;
        if (top < frame) {
            root.current?.scrollIntoView();
        }
    };

    const go = (key: string) => {
        const section = all.get(key)?.section;
        if (section) {
            setQuery('');
            setTab(tabOf(section.key));
            setOpened((current) => [...current, section.key]);
            setAdvanced((current) => [...current, section.key]);
            setGoal({tab: tabOf(section.key), section: section.key, setting: key});
            address(key);
        }
    };

    // To the setting asked for, once there are settings on the page: to the
    // one it waits for where it is not in view, and to the top of its section
    // where that is not either.
    React.useEffect(() => {
        if (!goal || Object.keys(settings).length === 0) {
            return;
        }
        setGoal(null);
        const page = root.current;
        const section = page?.querySelector<HTMLElement>(`[data-section="${goal.section}"]`);
        if (!goal.section || !section) {
            return;
        }
        const row = [goal.setting, CONDITIONS[goal.setting || '']?.setting].
            map((key) => section.querySelector<HTMLElement>(`[data-setting="${key}"]:not([hidden])`)).
            find(Boolean);
        if (row) {
            row.scrollIntoView({block: row.offsetHeight > window.innerHeight / 2 ? 'start' : 'center'});
        } else {
            section.scrollIntoView({block: 'start'});
        }
        (row || section).querySelector<HTMLElement>('.vntv-console-control :is(input, textarea, select, button):enabled')?.focus({preventScroll: true});
    }, [goal, settings]);

    const move = (event: React.KeyboardEvent<HTMLDivElement>) => {
        // Alt and an arrow is the browser's Back.
        if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
            return;
        }
        const at = TABS.findIndex((candidate) => candidate.key === tab);
        const to = {ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: TABS.length - 1}[event.key];
        if (to !== undefined) {
            event.preventDefault();
            const next = (to + TABS.length) % TABS.length;
            show(TABS[next].key);
            (tabs.current?.children[next] as HTMLElement | undefined)?.focus();
        }
    };

    const drawSection = (section: SchemaSection, here: boolean, where: string) => {
        const open = opened.includes(section.key);
        const view = viewOf(section, values, open);
        const hit = hits.get(section.key) || [];
        const wide = advanced.includes(section.key);
        const master = MASTERS[section.key];
        const feature = FEATURES.find((candidate) => candidate.section === section.key);
        const shownNow = searching ? hit.length > 0 : here;

        const row = (setting: SchemaSetting, isAdvanced: boolean) => {
            const inView = isAdvanced ? wide && view.advanced.includes(setting.key) : view.plain.includes(setting.key);

            // One that is changed stays in view until it is saved: the dot on
            // the tab says there is one.
            const kept = isUnsaved(setting, propsOf(setting.key));

            return (
                <Row
                    key={setting.key}
                    setting={setting}
                    props={propsOf(setting.key)}
                    shown={searching ? hit.includes(setting.key) : here && (inView || kept)}
                    master={setting.key === master}
                >
                    {setting.key === feature?.setting ? (
                        <Needs
                            feature={feature}
                            values={values}
                            settingOf={settingOf}
                            go={go}
                        />
                    ) : null}
                </Row>
            );
        };

        const set = (list: string[], on: boolean) => (on ? [...list, section.key] : list.filter((key) => key !== section.key));
        const isAdvanced = (setting: SchemaSetting) => (ADVANCED[section.key] || []).includes(setting.key);
        const foldable = master !== undefined && section.settings.length > 1 && values(master) !== true;

        return (
            <section
                key={section.key}
                className='vntv-console-section'
                data-section={section.key}
                aria-labelledby={`matty-section-${section.key}`}
                hidden={!shownNow}
            >
                <header className='vntv-console-head'>
                    <h3
                        id={`matty-section-${section.key}`}
                        className='vntv-console-heading'
                    >
                        {searching ? <span className='vntv-console-where'>{`${where} › `}</span> : null}
                        {section.title}
                    </h3>
                    {section.subtitle ? <p className='vntv-console-sub'><HelpLine text={section.subtitle}/></p> : null}
                </header>
                {section.settings.filter((setting) => !isAdvanced(setting)).map((setting) => row(setting, false))}
                {!searching && view.advanced.length > 0 ? (
                    <button
                        type='button'
                        className='vntv-console-fold'
                        aria-expanded={wide}
                        onClick={() => setAdvanced((current) => set(current, !wide))}
                    >{wide ? 'Hide the advanced settings' : `Advanced: ${view.advanced.length} more ${view.advanced.length === 1 ? 'setting' : 'settings'}`}</button>
                ) : null}
                {section.settings.filter(isAdvanced).map((setting) => row(setting, true))}
                {!searching && foldable ? (
                    <button
                        type='button'
                        className='vntv-console-fold'
                        aria-expanded={open}
                        onClick={() => setOpened((current) => set(current, !open))}
                    >{open ? 'Hide the settings while this is off' : `Show the other ${view.folded.length === 1 ? 'setting' : `${view.folded.length} settings`}`}</button>
                ) : null}
            </section>
        );
    };

    const drawFeature = (feature: Feature) => {
        const section = all.get(feature.setting)?.section;
        const props = propsOf(feature.setting);
        if (!section || !props) {
            return null;
        }
        const title = `matty-feature-${feature.section}`;

        return (
            <li
                key={feature.section}
                className='vntv-console-feature'
            >
                <div className='vntv-console-words'>
                    <button
                        type='button'
                        id={title}
                        className='vntv-console-link'
                        onClick={() => go(feature.setting)}
                    >{section.title}</button>
                    <p className='vntv-console-sub'><HelpLine text={firstSentence(section.subtitle || '')}/></p>
                    <Needs
                        feature={feature}
                        values={values}
                        settingOf={settingOf}
                        go={go}
                    />
                </div>
                <Switch
                    on={values(feature.setting) === true}
                    off={props.disabled || props.setByEnv}
                    labelId={title}
                    onChange={(on) => props.onChange(props.id, on)}
                />
            </li>
        );
    };

    const overview = (
        <>
            {isSet(values(START)) ? null : (
                <section className='vntv-console-section vntv-console-start'>
                    <h3 className='vntv-console-heading'>{'Start here'}</h3>
                    <p className='vntv-console-sub'>{'Tell Matty where Broadcast Box is, and save. Then open Matty from the App Bar. Everybody, you included, unlocks it with the bearer token their streaming software publishes with. With Broadcast Box’s admin token entered too, Matty makes people theirs. Under Access you can let people in without one.'}</p>
                    <button
                        type='button'
                        className='vntv-pill'
                        data-tone='primary'
                        onClick={() => go(START)}
                    >{'Set the Broadcast Box URL'}</button>
                </section>
            )}
            <div className='vntv-console-groups'>{TABS.map((group) => {
                const features = FEATURES.filter((feature) => all.has(feature.setting) && tabOf(feature.section) === group.key);

                return features.length === 0 ? null : (
                    <section
                        key={group.key}
                        className='vntv-console-section'
                        aria-labelledby={`matty-group-${group.key}`}
                    >
                        <h3
                            id={`matty-group-${group.key}`}
                            className='vntv-console-heading'
                        >{group.title}</h3>
                        <ul className='vntv-console-features'>{features.map(drawFeature)}</ul>
                    </section>
                );
            })}</div>
        </>
    );

    let status = '';
    if (searching) {
        status = count === 0 ? `Nothing here matches “${query.trim()}”.` : `${count} ${count === 1 ? 'setting matches' : 'settings match'}.`;
    }

    return (
        <div
            ref={root}
            className='vntv vntv-admin vntv-console ignore-marking'
        >
            <div className='vntv-console-bar'>
                <input
                    className='vntv-input vntv-console-search'
                    type='search'
                    aria-label='Find a setting of Matty'
                    placeholder='Find a setting'
                    value={query}
                    onChange={(event) => setQuery(event.target.value)}
                    onKeyDown={(event) => {
                        // Enter would press the page's Save.
                        if (event.key === 'Enter') {
                            event.preventDefault();
                        } else if (event.key === 'Escape' && query !== '') {
                            event.preventDefault();
                            setQuery('');
                        }
                    }}
                />
                <div
                    ref={tabs}
                    className='vntv-console-tabs'
                    role='tablist'
                    aria-label='Settings of Matty'
                    onKeyDown={move}
                >
                    {TABS.map(({key, title}) => {
                        const on = key === tab;
                        const dirty = schema.some((section) => tabOf(section.key) === key && unsaved(section));

                        return (
                            <button
                                key={key}
                                type='button'
                                role='tab'
                                id={`matty-tab-${key}`}
                                className='vntv-console-tab'
                                aria-selected={on && !searching}
                                aria-controls={`matty-panel-${key}`}
                                tabIndex={on ? 0 : -1}
                                onClick={() => show(key)}
                            >
                                {title}
                                {dirty ? (
                                    <span
                                        className='vntv-console-dot'
                                        role='img'
                                        aria-label='has changes not saved yet'
                                        title='Has changes not saved yet'
                                    />
                                ) : null}
                            </button>
                        );
                    })}
                </div>
            </div>
            <p
                className='vntv-console-status'
                role='status'
            >{status}</p>
            {TABS.map(({key, title}) => {
                const here = key === tab;

                return (
                    <div
                        key={key}
                        id={`matty-panel-${key}`}
                        role='tabpanel'
                        aria-labelledby={`matty-tab-${key}`}
                        hidden={searching ? !sectionsOf(key, known).some((section) => hits.has(section)) : !here}
                    >
                        {key === OVERVIEW ? here && !searching && overview : sectionsOf(key, known).map((name) => {
                            const section = schema.find((candidate) => candidate.key === name);

                            return section ? drawSection(section, here, title) : null;
                        })}
                    </div>
                );
            })}
        </div>
    );
};

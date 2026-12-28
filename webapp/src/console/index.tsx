import React from 'react';

import {ConsolePage} from './ConsolePage';
import {publish, withdraw} from './store';

// What Mattermost draws the plugin's settings page with. plugin.json marks
// every section "custom", so Mattermost asks for a component for each, and
// for each setting's; this gives it both, and the page is one page of its
// own (ConsolePage.tsx) in the place of the first section.
//
// "fallback" in plugin.json is for when none of this is there: while the
// plugin does not run, Mattermost draws the sections itself, so a setting
// that stops the plugin from starting can still be put right.

// [section key, [setting key, …]] of every section of plugin.json, put in by
// webpack (build/console-keys.js): only the keys, since the texts are in
// Mattermost's own copy, and every browser that opens Mattermost loads this
// bundle.
declare const CONSOLE_KEYS: Array<[string, string[]]>;

type Registry = {
    registerAdminConsoleCustomSection: (key: string, component: React.ComponentType<any>) => void;
    registerAdminConsoleCustomSetting: (key: string, component: React.ComponentType<any>, options?: {showTitle: boolean}) => void;
};

// Mattermost makes an element of this for each setting, with its value and
// what changes it. The page takes those from the element and draws the
// setting itself, so this is never drawn.
const Handed: React.FC = () => null;

// Drawn again only when what was published changed, never because Mattermost
// drew the section again: that is one step before the new values are
// published, and a box drawn with the old one then would have what was just
// typed taken out and put back, and the caret moved to its end.
const Page = React.memo(ConsolePage);

function sectionFor(key: string, first: boolean): React.FC<{settingsList?: React.ReactNode}> {
    return function MattySection({settingsList}) {
        // Before the browser paints, so that what is typed is never drawn a
        // step behind.
        React.useLayoutEffect(() => publish(key, settingsList), [settingsList]);
        React.useLayoutEffect(() => () => withdraw(key), []);

        return first ? <Page/> : null;
    };
}

export function registerConsole(registry: Registry): void {
    CONSOLE_KEYS.forEach(([section, settings], index) => {
        registry.registerAdminConsoleCustomSection(section, sectionFor(section, index === 0));
        for (const setting of settings) {
            registry.registerAdminConsoleCustomSetting(setting, Handed, {showTitle: false});
        }
    });
}

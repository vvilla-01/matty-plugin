import type React from 'react';

import {AdminAccess} from './components/AdminAccess';
import {AdminAnnouncements} from './components/AdminAnnouncements';
import {AdminAppCheck} from './components/AdminAppCheck';
import {AdminAirtime} from './components/AdminAirtime';
import {AdminBirthdays} from './components/AdminBirthdays';
import {AdminBotAvatar} from './components/AdminBotAvatar';
import {AdminBrand} from './components/AdminBrand';
import {AdminChannelPictures} from './components/AdminChannelPictures';
import {AdminClips} from './components/AdminClips';
import {AdminHistory} from './components/AdminHistory';
import {AdminInactive} from './components/AdminInactive';
import {AdminMediaCache} from './components/AdminMediaCache';
import {AdminMinimum} from './components/AdminMinimum';
import {AdminNtfy} from './components/AdminNtfy';
import {AdminNtfyTest} from './components/AdminNtfyTest';
import {AdminPublishKeysTest} from './components/AdminPublishKeysTest';
import {AdminPictureFormats} from './components/AdminPictureFormats';
import {AdminPurge} from './components/AdminPurge';
import {AdminPush} from './components/AdminPush';
import {AdminVoice} from './components/AdminVoice';
import {AdminSettingsBackup} from './components/AdminSettingsBackup';
import {AdminSounds} from './components/AdminSounds';
import {AdminStills} from './components/AdminStills';
import {AdminTheme} from './components/AdminTheme';
import {AdminTwitch} from './components/AdminTwitch';
import {AdminUpdate} from './components/AdminUpdate';
import {AdminSteam} from './components/AdminSteam';
import {AdminHytale} from './components/AdminHytale';
import {AdminLevels} from './components/AdminLevels';

// The cards on System Console > Plugins > Matty, one per "custom" setting in
// plugin.json, by its lowercased key. The page (console/Row.tsx) draws the
// setting's name and help itself, and the card under them.
export type AdminSetting = {
    key: string;
    component: React.ComponentType<any>;
};

export const ADMIN_SETTINGS: AdminSetting[] = [
    // Who is let in to watch without a bearer token, and unlinking somebody's
    // stream (design/lock-screen.md 8.1). Admin routes only, so it works for
    // a system admin whose own panel is locked.
    {key: 'accesslist', component: AdminAccess},

    // The app check: this plugin's own release in one line, and who has
    // proved a genuine Matty and who has not. Read-only.
    {key: 'appchecklist', component: AdminAppCheck},

    // Minimum Matty version: no minimum, the latest release of Matty, or a
    // version, stored as "", "latest" or the version in the same setting.
    // The one editor here besides the birthday list that is saved with the
    // page's Save button.
    {key: 'minimumappversion', component: AdminMinimum},

    // Updates for the plugin itself: the version running, the newest
    // release the last look found, Check now, and Install, or why a newer
    // version cannot be installed from here.
    {key: 'updatestatus', component: AdminUpdate},

    // Push notifications: whether pushes can go out, and how many phones get
    // them, by push server, never by person. Read-only.
    {key: 'pushstatus', component: AdminPush},

    // Talking from Matty: the voice port, the addresses phones are given,
    // and how many people talk from the app now, never who. Read-only.
    {key: 'voicetalkstatus', component: AdminVoice},

    // Recorded airtime: what is stored, taking a copy out, putting one back.
    {key: 'airtimetools', component: AdminAirtime},

    // Adding, editing and removing a birthday happens here and nowhere else:
    // the System Console is behind manage_system, so the list is admin-only by
    // construction rather than by a check.
    {key: 'birthdays', component: AdminBirthdays},
    {key: 'botavatar', component: AdminBotAvatar},
    {key: 'themetools', component: AdminTheme},

    // Backing the settings up and putting them back.
    {key: 'settingsbackup', component: AdminSettingsBackup},

    // The emblem, the App Bar glyph and the ghost. Stored by the plugin rather
    // than in the configuration, so like the bot's picture they save
    // themselves and never touch the page's Save button.
    {key: 'artwork', component: AdminBrand},
    {key: 'channelpictures', component: AdminChannelPictures},

    // The preview pictures on the Live now cards, and who took them: take one
    // down, or stop somebody sharing them.
    {key: 'previewpictures', component: AdminStills},

    // How the AVIF test goes: how many pictures the server made a copy of,
    // how much smaller they are, and how long making them took. Read-only.
    {key: 'pictureformats', component: AdminPictureFormats},

    // Clips on the server: every clip kept, who made them, what is being
    // recorded, and who is stopped from clipping. For any system admin,
    // whether or not they have linked a stream, and with its own player, since
    // the console renders none of the places the Clips dialog lives.
    {key: 'clipsadmin', component: AdminClips},

    // Remembered titles (media lookups): how much the server keeps of what it
    // looked up, and forgetting it.
    {key: 'mediacache', component: AdminMediaCache},

    // Twitch connections (design/twitch-live.md 2.4): the OAuth Redirect URL
    // to add to the Twitch application, who has connected, disconnecting and
    // blocking them, and deleting everything the plugin holds from Twitch.
    // Admin routes only, and all of it works whatever the switch says.
    {key: 'twitchsetup', component: AdminTwitch},

    // Steam connections and Hytale connections (design/3.4.0.md 3.8 and
    // 4.7), in Twitch's card's idiom: where each service sends people back
    // to, whether it is set up, who has connected, disconnecting and
    // blocking them, and deleting everything the plugin holds from it. Admin
    // routes only, all of it whatever the switches say, and nobody's Steam
    // status, since the cards work for a locked admin.
    {key: 'steamsetup', component: AdminSteam},
    {key: 'hytalesetup', component: AdminHytale},

    // Sounds on the server (design/3.2.0.md 7.11): every sound on the
    // soundboard, with Listen and Delete; who is blocked from it; whether
    // the plugin's Mumble account can play; and starting the board again when
    // its list cannot be read.
    {key: 'soundsadmin', component: AdminSounds},

    // Announcements: every one with when it posts next and what it posted
    // last, and the editor over the whole window with its live preview.
    // Admin routes only, all acting at once; the page's Save button is for
    // Post announcements alone.
    {key: 'announcements', component: AdminAnnouncements},

    // History cleanup: what the settings as saved would delete, Count, and
    // Confirm, without which no run starts; Pause, and the run log. Admin
    // routes only, and nothing here deletes anything: the nightly run does.
    {key: 'historycleanup', component: AdminHistory},

    // Database cleanup: how many deleted messages wait to be removed for good
    // with the settings as saved, and what the last runs removed. Read-only:
    // the settings above it decide.
    {key: 'databasecleanup', component: AdminPurge},

    // Inactive accounts: who is next with the settings as saved, and what
    // was done last. Read-only: the settings above it decide.
    {key: 'inactiveaccounts', component: AdminInactive},

    // XP on the server (levels.go): how many people have XP and the top ten,
    // setting or resetting somebody's XP or everybody's, and Export and
    // Import. Admin routes only, and all of it whatever the switch says.
    {key: 'levelsadmin', component: AdminLevels},

    // Bearer tokens made here: whether Broadcast Box takes the admin token on
    // the page, saved or not.
    {key: 'broadcastboxadmintest', component: AdminPublishKeysTest},

    // Notices to ntfy: a test with what is on the page, saved or not.
    {key: 'ntfytest', component: AdminNtfyTest},

    // Whether they get through, a notice of an admin's own, and the last ones
    // with Take back. Admin routes only, all acting at once with the settings
    // as saved.
    {key: 'ntfynotices', component: AdminNtfy},
];

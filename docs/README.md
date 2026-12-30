# Matty Plugin

Matty Plugin is the companion of [Matty for Android](https://github.com/vvilla-01/matty) and
[Matty Plasma](https://github.com/vvilla-01/matty-plasma), two apps for Mattermost: one panel beside chat for your own
[Broadcast Box](https://github.com/Glimesh/broadcast-box)'s live streams. Today that means watching
them without leaving Mattermost, clipping and sharing their best moments, planning streams and
sharing the plans, seeing who is in Mumble, awards and achievements, birthdays and, when an admin
switches them on, who is live on Twitch, people's Steam status and Hytale names, a soundboard for
whoever is in Mumble, push notifications for Matty, the oldest Matty the server answers,
word of a newer release of the plugin, which a system admin installs from the System Console or from Matty,
announcements by the bot, copies of the pictures people post from other sites, levels for chatting, colours and a picture behind people's names, letting
everybody in without a token, when everybody is free for a stream by the work hours they enter, a nightly cleanup of old messages, removing deleted ones from the database for good, deactivating accounts nobody uses
any more, and notices about the server to an ntfy server of the admin's choice. Click its icon in the App Bar, unlock it once with your bearer token, and
everyone who is live is there; when a streamer is live, a red dot appears next to their name
everywhere in Mattermost.

Mattermost lists the plugin as **Matty** (Plugin Management, and **System Console > Plugins >
Matty**). What people on a server see it called is that server's own choice: the setting **Name**,
under [Name and artwork](install.md#name-and-artwork), which is Matty until an admin changes it. This
manual writes the sentences people read with the default, such as "Matty is locked."; on a server
with a name of its own, that name stands there instead.

## The chapters

1. [Getting started](install.md): What Matty Plugin does, installing it on a new server, its settings, giving it your own name and artwork, its bot and backing the settings up.
2. [Upgrading](upgrading.md): What to do when upgrading to each release, and what is new in each.
3. [Unlocking and streaming](unlocking.md): The lock screen and the bearer token, letting everybody in, the red dot, stream notes, and hashtags and @names in titles.
4. [The panel](panel.md): The bar at the bottom, your colours and a picture behind your name, where to stream to, Live now, clips, the player, threads, and how the panel looks.
5. [Up next, Twitch, Steam and Hytale](up-next.md): Planning streams, work hours and when everybody is free, movie and game lookups, and the optional Twitch, Steam and Hytale connections.
6. [Voice and birthdays](voice.md): Who is in Mumble, which of its channels are shown, talking in its channels from Matty, voice over TCP, the soundboard, Mumble chat in a channel, and birthdays.
7. [Airtime and awards](awards.md): Airtime and medals, Top Snoopers, awards, biggest fans, achievements and levels.
8. [Push notifications](push.md): Notifications on phones through a UnifiedPush app, without Matty staying connected: switching them on, what is sent where, your own push server, the status card, a lost phone, and when pushes do not arrive.
9. [Plugin updates](updates.md): Looking on GitHub for a newer release, being told of it, installing it from the System Console or from Matty and what that needs, the card, and what to do when a new version does not start.
10. [Building and how it works](building.md): Building from source, signing a release, how the plugin works, and the API that Matty uses.
11. [Security and limitations](security.md): The security posture, signed releases, the app check, a minimum Matty version, last online, work hours, and notes and limitations.
12. [Announcements](announcements.md): Posts by the bot, once or on a schedule, with a card under the message: the editor and its preview, schedules and time zones, links that open an app, and when copies are posted, late or missed.
13. [History cleanup](history.md): Deleting messages older than a number of days every night, pinned messages kept: what is and is not deleted, threads, counting and confirming, the nightly run and its log.
14. [Database cleanup](database-cleanup.md): Removing deleted messages from Mattermost's database for good every night, with their files: what goes and what never does, how long deleted messages are kept, the nightly run, its report, and coming from a script of your own.
15. [Inactive accounts](inactive.md): Resetting the passwords of accounts nobody has used for 30 days and deactivating them after 60: the warning before each, and when it is emailed, what counts as using one, who is left alone, and letting somebody back in.
16. [Pictures from other sites](pictures.md): Keeping copies of the GIFs and pictures people post from other sites and of link previews: switching it on, browsers and the reverse proxy, GIPHY, the GIF picker through this server, what is kept and for how long, and what is sent where.
17. [Notices to ntfy](ntfy.md): Telling the admins of new versions, trouble and nightly cleanups on their phones through an ntfy server, sending announcements there too, writing a notice, and replacing the access token from a script.

Also in this repository: [LOCKDOWN.md](../LOCKDOWN.md), on putting Broadcast Box behind a reverse
proxy and a firewall, and [contract/README.md](../contract/README.md), the API both clients, the web
panel and Matty, code against.

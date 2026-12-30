[The Matty Plugin manual](README.md)

# Announcements

## What it does

The plugin's bot can post announcements: a message with a card under it, in the channels a system
admin chooses, once at a date and time or again and again on a schedule. A reminder to update an
app every Monday morning, say, with the app's picture, its name and a link to it.

Announcements are off until an admin switches them on, and only system admins can see, make or
change them. They are kept in **System Console > Plugins > Matty > Announcements**:

- **Post announcements.** Off, the default: nothing is posted, and the list is kept. On: each
  announcement posts when it is due. Save the page after changing it.
- **Announcements.** The list, with **New announcement**. Everything on it acts at once, with no
  Save needed. It starts with a [ready-made one](#the-ready-made-announcement).

Each copy is an ordinary post by the bot with a message attachment, which Mattermost's own apps,
its web and desktop app and Matty all draw. Nothing has to be installed or changed anywhere else.

## Mattermost's own System-wide Notifications

Mattermost has a feature of its own for telling everybody something: **System Console > Site
Configuration > System-wide Notifications**. It is a coloured bar across the top of every page, and
it stays until an admin switches it off or, where the admin allows it, until the reader dismisses it.

- Use the bar for what everybody has to know right now, such as maintenance tonight. It is there
  whichever channel somebody has open. It notifies nobody and leaves nothing behind.
- Use an announcement for what belongs in a channel: it can post on a schedule, notify the people in
  the channel, show a card with a picture, and be found again later.

The bar is Mattermost's. The plugin doesn't change it, and it works with or without the plugin.
It needs Mattermost Enterprise Edition, where it is also there without a paid license (Mattermost
Entry). Mattermost Team Edition doesn't have it. Matty for Android from 0.1.45 and Matty Plasma
from 0.43.0 show the bar as well, with the admin's text and colours.

## The list

Each announcement shows its name, its schedule, its channels, when it posts next (or that it is
paused, or finished) and what it posted last. Beside it:

- **Edit** opens the editor.
- **Duplicate** opens the editor on a copy, as a new announcement that starts from now.
- **Pause** stops it posting; **Resume** starts it again from its next time on. Nothing is posted
  for the times it was paused. When it has no time left to post, as a one-time announcement whose
  time passed while it was paused, the card says so when it is resumed.
- **Post now** posts it at once in every channel it goes to, after a second press. It needs **Post
  announcements** on. A copy posted now counts as the newest copy, for removing and pinning. The
  card then says whether it was posted everywhere, in only some of the channels, or nowhere, with
  the reason.
- **History** shows its last 50 copies, newest first: when each was posted and where, whether it
  was late, pinned or edited, what was not posted and why, and what was missed.
- **Delete** deletes it, after a second press. Copies already posted stay in their channels, and
  keep their pictures while they stand.

A server keeps up to 100 announcements.

## The ready-made announcement

Every server's list starts with one announcement, **Get the Matty apps**: an advertisement for the
official Matty apps, with a large picture, a button to download Matty for Android, another for Matty
on Linux and the TV, and links for keeping both up to date. It serves as an example too. It is an
announcement like any other, so change it, pause it or delete it as you like.

- It posts **once a month, on the first Saturday at 12:00**, once **Post announcements** is on. While
  that is off, as it is by default, it posts nothing. Its first time is at least a day after it came
  to the list, so there is time to change it. **Post now** posts it without waiting.
- It posts in **Town Square** of the oldest team, the channel everybody in that team is in. It
  notifies nobody, and each new copy takes the one before it away.
- Its noon is in the time zone set for [birthdays](voice.md#birthdays) or, where none is set, in
  that of the system admin who has been here longest. Where Mattermost knows neither, it is UTC. The
  editor shows the zone, under **When**.

The plugin puts it in the list once in a server's life, at the first start of a version that has it.
It needs the **Site URL** and a team, and waits for both. A deleted one never comes back, and an
update of the plugin does not change it. Its pictures follow the **Site URL** when that changes, in
the copies posted from then on. To have it again after deleting it, make a new one: the pictures
stay at `/plugins/ceo.villa.matty/static/announce/` followed by `6d61747479000001` (the large one),
`6d61747479000002` and `6d61747479000003` (the buttons).

It shows how a picture becomes a button. In the card's text,
`[![Get Matty](https://example.com/button.png =300x83)](https://example.com/get)` is a picture 300
wide that leads to a link. A large picture is drawn larger from the card's text than from **Large
picture**: Mattermost draws it up to 350 high there. Matty for Android and Matty Plasma draw both the
same way from the versions after 0.1.45 and 0.43.0. Before that, Matty for Android shows each button as
a link with its words, and Matty Plasma shows the button's Markdown as it is written.

## The editor

**New announcement** and **Edit** open the editor over the whole window: the form on the left and,
on the right, a preview drawn the way Mattermost draws the post, which follows every change as it is
typed. On a narrow window the preview is under the form.

- **Name.** For the list only; nobody else sees it.
- **Channels.** Up to 20, public or private, never direct or group messages. Type part of a
  channel's name to find it. A private channel is found by typing `team/channel`, the names in its
  address. The bot joins each channel it posts in. Where Mattermost does not let it join, the copy
  is still posted, but its @here or @channel notifies nobody, and its history says so.
- **Message.** Markdown, as in any message: `[words](https://example.com)` is a link. With
  **Notify**, the @here or @channel in front counts toward the length Mattermost takes in one post.
- **Notify.** Nobody, the default; **@here**, the people in the channel who are online; or
  **@channel**, everybody in it. Typing `@here`, `@channel` or `@all` in the message, the card's
  text, the words above it or a field's value is refused, even in italics or after a mark such as
  `-` or `.`, as Mattermost still notifies for those; only a letter or a digit right before the `@`
  or right after the word, as in an email address, lets it stand. This is the one place to choose
  it.
- **Card.** A colour down its left edge; words above it; an author, with a small picture and a
  link; a title, with a link; text; up to 25 fields, each a title and a value, and two short ones
  side by side; a large picture; a small picture at the top right; and a footer with a small
  picture. Text, the words above the card and fields' values take Markdown and its links. Every part
  is optional, but a message or a card is needed.
- **Pictures.** An `https` address, or **Upload**: PNG, JPEG, GIF, WebP or AVIF, up to 2 MB as it is
  sent: the browser makes an AVIF into a WebP, and a PNG or a JPEG too where that is clearly smaller. An uploaded
  picture is kept by the plugin and served from this server's own address, which needs the **Site
  URL** set (**Environment > Web Server**). Anybody who has its address can open it, signed in or
  not, as with a picture on any website. An uploaded picture stays while any announcement uses it,
  in a picture of its card or by its address in the message, the card's text, the words above the
  card or a field's value. It also stays while a copy that shows it still stands in its channel;
  only each announcement's last 50 copies count. It is never removed in its first 24 hours. Once a
  day the plugin removes the uploaded pictures nothing uses any more, so a picture uploaded and
  never saved, or replaced, goes a day or so later.
- **When.** **Once**, at a date and time; **Every few days**, every 1 to 365 days from a first day,
  such as 14 for every second Saturday when the first day is one; **Weekly**, on the days of the week
  chosen; or **Monthly**, on the weekday of the month that the first day is. With Saturday 6 February
  as the first day it posts on the first Saturday of every month. A fifth one, such as Friday 29
  January, stands for the last of the month. A time zone of its own, which starts as the admin's own
  Mattermost time zone. All but Once can have a last day.
- **Remove the previous copy when posting.** Each new copy takes the one before it in that channel
  away, so only the newest is there. A copy anybody but the bot has replied to is kept, since
  deleting a post deletes its replies too; its history says "kept: it has replies".
- **Pin the newest copy.** Each new copy is pinned, and the one before it unpinned.
- **Also send it to ntfy.** Each time it posts, it also goes to the ntfy topic for announcements, once
  however many channels it posts in. Everybody who may read that topic gets it. It needs **Send notices to
  ntfy**. See [Notices to ntfy](ntfy.md#announcements).
- **Also change the last copy posted in each channel.** Shown when editing an announcement that has
  posted. Save then changes the newest copy in each channel to match, in place.

**Send a test to me** posts the announcement as it is now, saved or not, to the admin's own direct
messages with the bot. A test notifies nobody, is in no history, and works while **Post
announcements** is off. It shows the real post in every app, the best way to check it before it
goes out.

**Save** checks the announcement again on the server and says, in one sentence, anything it cannot
take. A one-time announcement for a time already gone is refused, and so is a schedule whose last
day has passed.

## Links that open an app

The card's own links, on its title and its author, must be `https` or `http`. In the message, the
text and the fields any link can be written, but Matty opens only `https`, `http` and email links,
and a link such as `obtainium://` works only on a device with an app that takes it. The editor
warns of each such link under the preview, and again on Save, and suggests linking to an `https`
page that opens the app instead.
For Obtainium, that is the `https` link Obtainium's own site gives for adding an app.

## When it posts

The server looks once a minute, a couple of seconds after the minute, so a copy due at 09:00 is
posted at about 09:00:02. Times are the clock in the announcement's own time zone, so 09:00 stays
09:00 when summer time starts or ends. A time the clock skips, such as 02:30 on the night the clocks
go forward, is posted as far on as the clock jumped: 03:30 where it jumps an hour. A time the clock
passes twice, such as 01:30 on the night the clocks go back, is posted the first time.

Each time an announcement is due it is posted once, even with several Mattermost servers in a
cluster: the first server to claim that time posts it, and the others leave it.

Only the times from when an announcement was made, last had its schedule changed, or was last
resumed count, and only from when **Post announcements** was last switched on. So making one at
10:00 for 09:00 every day posts tomorrow, not now; moving today's time after today's copy does not
post a second one; and resuming one, or switching announcements back on, posts nothing for the time
it was off.

If a time is missed while the server is down or restarting, it is posted late when the server is
back, if that is within 6 hours, and its history says "late". Later than that it is not posted,
and its history says it was missed. When several times were missed, only the newest can be posted
late. Times missed more than 7 days ago are not looked for.

A copy that cannot be posted, because its channel is gone or archived, the bot is not ready, or
Mattermost refuses it, is in the history with the reason, and the rest of the channels still get
theirs.

Each copy is in the history as being posted from the moment its time is claimed. If the server
stops before the copy is posted, the time is not posted again, and 10 minutes later its history
says "The server stopped before this copy was posted.", even if the announcement is paused or
**Post announcements** is off by then.

## Backups

Announcements, their pictures and their histories live in the plugin's own store, not in
Mattermost's configuration, so a [settings backup](install.md#backing-the-settings-up) does not hold
them. **Post announcements** is in it.

## The routes

The System Console card uses these, under `/plugins/ceo.villa.matty`. Each needs a system admin's
session (`manage_system`), like every route under `/api/v1/admin/`, and a `GET` needs the header
`X-Requested-With: XMLHttpRequest` too. A refusal is
`{"error": "<sentence>", "code": "<a word>"}`. `contract/README.md`, "For system admins", describes
them for a client that is not the System Console.

- `GET /api/v1/admin/announcements`: `{"on", "zone", "ntfy"?, "announcements": [...]}`, each with `next`,
  `finished`, `last` and `channelNames`.
- `POST` and `PUT /api/v1/admin/announcements` `{"announcement": {...}, "editLast"?: true}`: make or
  change one; `{"announcement", "warnings", "edited"?}`.
- `DELETE /api/v1/admin/announcements?id=<id>`.
- `POST /api/v1/admin/announcements/pause` `{"id", "paused"}`.
- `POST /api/v1/admin/announcements/test` `{"announcement": {...}}`: up to 10 a minute.
- `POST /api/v1/admin/announcements/now` `{"id"}`: `{"copies": [...]}`; 409 while **Post
  announcements** is off.
- `GET /api/v1/admin/announcements/history?id=<id>`: `{"copies": [...], "channelNames": {...}}`.
- `POST /api/v1/admin/announcements/image`, the picture as the body: `{"url"}`.
- `GET /api/v1/admin/announcements/channels?q=<words or team/channel>`: `{"channels": [{"id",
  "name", "private"?}], "note"?}`, at most 20.
- `GET /static/announce/<id>`: an uploaded picture, or one of the ready-made announcement's, with no
  session needed; 404 when there is none,
  and 503, never cached, when too many others are being read just then.

## For testers

What only a real server shows:

1. On a server that never had the plugin, or an earlier version of it, the list has **Get the Matty
   apps**, with its first Saturday at least a day away. Switch on **Post announcements**, save, and
   press **Post now**: Town Square has one copy with the large picture and both buttons, and each
   button opens its page. Delete it and restart the plugin: it stays away.
2. Make an announcement for a channel, with a message, a card with a picture uploaded and a title
   link, weekly on today, two minutes ahead. The preview follows each change.
3. Press **Send a test to me**. The bot's direct message has the message and the card, with no
   @here, and the card is laid out as the preview draws it.
4. Wait for the time. One copy appears in the channel at about two seconds past the minute; on a
   cluster, still one.
5. Turn on **Pin the newest copy** and **Remove the previous copy when posting**, reply to the copy
   as another person, and press **Post now** twice. The new copy is pinned, the old one stays and
   is unpinned, and **History** says "kept: it has replies".
6. Edit the message with **Also change the last copy posted in each channel** ticked and save. The
   newest copy changes in place, in the browser and in Matty.
7. Stop the server for ten minutes over a due time and start it again. The copy is posted late,
   and **History** says so.

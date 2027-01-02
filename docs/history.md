[The Matty Plugin manual](README.md)

# History cleanup

History cleanup deletes chat messages older than a number of days, every night, at an hour you
choose. Pinned messages are kept. It is for servers on Mattermost Entry and Team Edition, where
Mattermost's own data retention is not available.

**It is off by default.** Switching it on deletes nothing by itself: nothing is deleted until a system
admin has pressed **Count** on its card, read what would go, and pressed **Confirm**. The first run
is the night after that, at the earliest.

**There is no undo.** A deleted message stays in Mattermost's database, marked deleted, but nothing in
Mattermost, the plugin or Matty brings it back. A backup of the database taken before the run brings
messages back, but not files removed from disk, unless the file storage was backed up too. The
backup also brings back the cleanup's own state from that time, confirmed as it was then and not
paused. So press **Pause**, or switch the cleanup off, as soon as the restore is done. Do not wait
for the next night: during the cleanup's two hours a run may start again within minutes, and deletes
the restored messages again. Only after a backup that is more than a day old does it wait a day first.
Switching it off before the restore holds only when the settings are kept in a config file, not in the
database.

## What is deleted, and what is not

- **Deleted**: every message, in the channels it cleans, that is older than the number of days you
  set and is not pinned (see [Threads](#threads) for the exceptions). Replies count as messages.
  System messages, such as "joined the channel", count too.
- **How**: with Mattermost's own delete, the same as when somebody deletes a message. The message is
  gone for everybody, on every device, in search, in saved messages and in threads. Mattermost
  keeps the row in its database, marked deleted, as it does for every deleted message. So the
  cleanup does not make the database smaller, and an admin who reads the database directly can
  still read a deleted message. [Database cleanup](database-cleanup.md), a setting of its own, removes
  those rows for good some days later.
- **Files**: with **Files of deleted messages** set to **Remove from disk** (the default), the file
  attached to a deleted message, its thumbnail and its preview are removed from the server's disk,
  unless another message that is kept uses the same file (a forwarded copy, say). This works only
  with Mattermost's **Local file system** storage, and only under its storage directory: nothing
  outside it is ever touched. With any other storage (Amazon S3 and the like) the files stay where
  they are, and the card says so. Set to **Leave on disk**, they always stay.
- **Kept**: pinned messages, always. Archived channels, always: Mattermost does not delete in them,
  so they are skipped, and the count says how many there are and how many old messages they hold.
  Direct and group messages, unless **Direct and group messages too** is on.
- **Not touched**: anything newer than the cutoff, the channels themselves, people's accounts,
  reactions (they stay in the database with their message), and anything the plugin keeps of its own:
  clips, airtime and awards.
- **Copies of [pictures from other sites](pictures.md)**, where the plugin keeps them, go the same night,
  unless a message that is left shows the picture too.

Matty and the web app both follow a deletion at once: the message leaves the screen like any other
deleted message.

## Threads

Deleting the first message of a thread in Mattermost deletes every reply under it, so the rules are
careful about threads:

- **Keep a thread whole when a message in it is pinned** (on by default): while the first message or
  any reply of a thread is pinned, nothing in that thread is deleted, however old.
- With it off, pinned messages still stay, and the other old replies go one by one.
- Either way, the first message of a thread stays while it has a pinned reply or a reply newer than
  the cutoff, because deleting it would delete them. Its old replies are deleted one by one (with the
  rule above on, only when nothing in the thread is pinned).
- A thread whose messages are all old and none pinned is deleted in one go.

Right before each delete the message is read again. If it has been pinned since, if a reply has
arrived under it, or if anything in its thread has been pinned, it is kept.

## The settings

In **System Console > Plugins > Matty**, on the **Chat** tab, section **History cleanup**:

| Setting | Default | What it does |
|---|---|---|
| Delete old messages | off | Switches the cleanup on. Switching it off voids the confirmation. |
| Keep the last (days) | 30 | Messages older than this are deleted. From 1 to 6 is taken as 7; blank or 0 is the default, 30. |
| Channels | Every channel | Every public and private channel of every team, only the channels listed, or every channel but the ones listed. |
| Channel list | *(empty)* | One channel a line, as `team/channel`, using the names in the URL. Lines starting with `#` are ignored. |
| Direct and group messages too | off | Off leaves everybody's direct and group messages alone, whatever Channels says. |
| Keep a thread whole when a message in it is pinned | on | See [Threads](#threads). |
| Files of deleted messages | Remove from disk | Or **Leave on disk**. See above. [Database cleanup](database-cleanup.md#files) goes by it too. |
| Hour to run (0 to 23) | 3 | When each night's run starts, in the time zone below. [Database cleanup](database-cleanup.md) and the daily deletion of [24/7 channels' chats](panel.md#the-chat-of-a-247-channel) go by it too. |
| Time zone | *(blank)* | An IANA name such as `Europe/London`. Blank is the server's own zone. The same two go by it. |
| Count and confirm | | The card: Count, Confirm, Pause and the run log. |

The cleanup needs Mattermost on **PostgreSQL**. On any other database it refuses to count or run, and
the card says so.

## Count and confirm

1. Switch on **Delete old messages**, choose the rest, and **Save**. The card reads the saved settings
   again on each Save.
2. On the card, press **Count**. It reads, without deleting anything, what a run would delete with the
   settings as saved: how many messages (and how many of them replies), in how many channels (each
   direct and group message counted on its own), with how many files and their size; how many old
   messages stay for a pinned message or under a newer reply; and how many archived channels are
   left alone. A large server takes a while; the card looks again by itself until the count is done.
3. Read it. If it is what you meant, press **Confirm**, then press it again. The card says when the
   first run starts: never on the day you confirm, at the earliest at the hour on the next night.

Each line of the channel list must name exactly one channel when you count and confirm, or both are
refused with a sentence naming the line. The channels are stored with the confirmation by their
ids, not their names.

**What voids a confirmation.** The confirmation keeps the values it was made with (the days, the
channels, direct messages, the thread rule and the files) and compares them with the settings
whenever they are saved and before each run:

- A change that would delete **more** voids it: fewer days, more channels (a channel added to the
  list, one taken off an "all but" list, or a wider choice under Channels), direct and group messages
  switched on, the thread rule switched off, or files switched to Remove from disk. The card says why,
  and nothing runs until you count and confirm again.
- A change that would delete **the same or less** keeps it: more days, fewer channels, direct
  messages off, the thread rule on, files left on disk, another hour or zone.
- Switching **Delete old messages** off voids it, so switching it on again needs a new count and
  confirmation.
- After the server or the plugin was off for more than a week, or the server's clock was changed by more
  than a week, it is voided as well, and the admin who confirmed is told in a direct message from the
  plugin's bot. By a clock that far ahead, no message at all may look new.
- A voided confirmation takes its count with it: **Confirm** takes only a count made after the void,
  even when the settings are back to what was confirmed.
- If a listed line names a different channel at a run than it did at the confirmation (a channel
  renamed, and another given its old name), or no channel at all, that run does not start. The run
  log names the line, and the admin who confirmed is told. Count and confirm again.

A [settings backup](install.md#backing-the-settings-up) carries the settings, never the count, the
confirmation or the run log. A server set up from the backup starts unconfirmed; restoring onto this
server keeps a confirmation only if the restored settings delete no more.

## The nightly run

- It starts at the hour, in the zone, and lasts at most two hours.
- It deletes at most 5 messages a second, so phones and browsers are not flooded with deletions.
- One server of a cluster runs it; the others leave it alone.
- Where it stops (the two hours, a pause, a change of the settings, the plugin stopping), it keeps
  its place, and the next night carries on from there. A big first backlog therefore takes several
  nights.
- It stops, too, when the server's clock is set back to before the run while it goes on: what is old
  was worked out by the clock at its start.
- **Pause** on the card stops a run under way at once, and no run starts while paused. **Resume**
  lets the next night's run start again.
- Saving a change to what the cleanup deletes (switching it off, the days, Channels, the channel
  list, direct messages, the thread rule or the files) stops a run under way at once, before its next
  delete, and so does a new confirmation. The next run goes by the settings saved.
- It does not start in the first 15 minutes after Mattermost or the plugin did, because the clock of a
  server that has just started may still be put right.
- After the server or the plugin was off for more than a day, or the server's clock was changed by more
  than a day, no run starts until a day later. By a clock that is ahead, new messages look old, and the
  day is there for you to notice. The run log says so, the admin who confirmed is told, and the next run
  on the card is the one after the wait. It is the same after a backup of the database that is more than
  a day old was restored. After more than a week, it needs a new count and confirmation
  ([what voids a confirmation](#count-and-confirm)).
- It does not start when the server's clock looks wrong, and the run log says so: when the clock
  reads earlier than the start of the last run, or when nobody but the plugin's bot has posted for
  longer than the cleanup keeps (taken as the clock being ahead; a message dated later than the clock
  reads does not count). Check the server's clock. While nobody posts, each night is refused and
  recorded, and the admin who confirmed is told on the first of those nights only. After a new
  confirmation, the admin who made it is told on the first such night after it.
- It does not start either when this night is earlier than the night of the last run: the clock was
  set back, or the hour or zone changed (a zone further west, say). A night that a run already had
  holds back every run until that night is over.

## The run log

Every run is recorded:

- On the card: the last 10 runs, each with what it deleted and why it stopped. **Download run log**
  saves the last 100 as `matty-history-runs.json`, with the settings each ran with and the counts per
  channel (direct and group messages are one line, named by nobody).
- In the server log: one line per run, "History cleanup ran", with the totals.
- In Mattermost's audit log, where that is set up: the event `mattyHistoryCleanup` for each run and
  `mattyHistoryCleanupConfirm` for each confirmation, with the admin who confirmed.
- Through [ntfy](ntfy.md), where that is set up and **Tell of the nightly cleanups** is on: one notice a night, for this
  and [Database cleanup](database-cleanup.md#who-is-told) together, with totals and no names.
- A direct message from the plugin's bot to the admin who confirmed, after each run, with the totals
  and why it stopped. Of nights in a row refused because nobody has posted, only the first under each
  confirmation is told.

## The routes

The card's requests, all under `/plugins/ceo.villa.matty/api/v1/admin/history`, for system admins
only (403 for anybody else). None of them deletes anything. `GET /admin/history` is answered only to a
request carrying `X-Requested-With: XMLHttpRequest` (403 without it); the run log's address can also
be opened as it is.

| Route | What it does |
|---|---|
| `GET /admin/history` | The card's view: the settings in force with the channel lines resolved, problems, the last count, the confirmation or why it was voided, the next run, paused, a run under way and the last 10 runs. |
| `POST /admin/history/count` | Starts a count. 202 with the view. 409 while switched off, on a database other than PostgreSQL, while a line cannot be used, or while a count is running. |
| `POST /admin/history/confirm` | `{"startedAt": <the count's startedAt>}`. Confirms that count. 409 when there is no finished count, it is not the latest, it is more than a day old or dated more than a day ahead of the server's clock, the settings changed since, or a confirmation was voided after it started. |
| `POST /admin/history/pause` | `{"paused": true}` or `{"paused": false}`. |
| `GET /admin/history/runs` | The run log as a JSON file. |

## How it reads the database

The plugin API has no way to list old messages or every private channel, so the cleanup reads
Mattermost's own tables through Mattermost's own connection to the database (the plugin driver): on
the main database server, with single SELECT statements and every value passed as a parameter. It
reads long-standing columns of Posts, Channels, Teams and FileInfo, and writes nothing with SQL:
every delete goes through the plugin API, so Mattermost does its own tidying, caches and events.

Before it removes a file, it checks that no kept message uses it. The check is one read for each
deleted message: the files, thumbnails and previews of that message and its replies at once. The
files go right after their message, so a run that stops part way leaves at most one deleted message
whose files were never checked. Mattermost makes no index on those paths, so on a server without
one, each of these reads goes through the whole file table.

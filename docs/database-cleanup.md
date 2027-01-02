[The Matty Plugin manual](README.md)

# Database cleanup

When somebody deletes a message, Mattermost hides it from everybody and keeps it in its database, marked
deleted. So does [History cleanup](history.md). Database cleanup removes those messages for good, every
night, with their files, their edit history and everything else that hangs on them. It replaces a script
of your own that deletes such rows with SQL.

**It is off by default**, and nothing is removed in the first 24 hours after you switch it on. Its card
says what would go before you do.

**There is no undo**, other than a backup of the database, and of the file storage for the files. If you
restore one, switch this off as soon as Mattermost is up again: the backup brings the setting back too, and
the messages it brings back are still marked deleted, so the next run would remove them again.

## What is removed, and what never is

A message is removed when it is marked deleted and has been for the number of days you set. It makes no
difference how old the message is, which channel it was in, direct messages and archived channels
included, or whether a person, History cleanup or a program deleted it.

Never removed:

- **A message that still stands.** Nor its edit history, nor a file that was taken off it in an edit:
  Mattermost keeps both marked deleted while the message is there. They go with the message.
- **A pinned message**, also when it is marked deleted. Then everything else in its thread that is marked
  deleted stays with it. The card says how many there are. To let such a message go one day, unpin it before
  you delete it. (A pinned message that still stands does not keep a deleted reply beside it: somebody
  deleted that one, and it goes like any other.)
- **The first message of a thread** while any reply under it is still in the database.
- **A message that was ever reported** (content flagging, in some editions of Mattermost), and its thread.
  Mattermost marks such a message deleted while it is under review, and may bring it back.

With a message go its older versions, files and their records, reactions, the thread's record and who
follows it, acknowledgements, priority, reminders, "saved" marks, translations and properties. Mattermost's
own way to remove a message for good leaves the last three behind.

Each night it also removes what earlier removals left in the database: older versions, deleted file
records and the rows above (all but the properties), when their message is gone.

## Files

Files go from the disk when **Files of deleted messages**, under History cleanup, says **Remove from disk**
(the default) and Mattermost keeps files on the **Local file system**. A file that any other message's
record names stays until the last of them goes. Only a plain file under Mattermost's storage directory is
ever removed, never a link or a folder. The folders of an upload go once they are empty and their day is over.
The file of a channel bookmark that was removed goes too, after the same number of days.

With **Leave on disk**, or with other storage (Amazon S3 and the like), the files stay where they are, and
so do their records in the database, because nothing else says which file is whose. The messages go all the
same.

The files go after the messages, and a file's record goes from the database once the file is gone. If a file
cannot be removed, or the run ends first, its record stays, and the next night tries again.

A file that is not where Mattermost's record says counts as gone. So that a disk that is not mounted, an old
copy of it, or a storage directory you have only just changed to, is not taken for one whose files are all
gone, the plugin leaves a small file there, `ceo.villa.matty/database-cleanup-storage`, and writes a new one
after every run. Where that is missing or another one, the first 24 hours start again, and a run under way
stops. If the plugin cannot write to the storage directory, or Mattermost does not find that file through its
own file storage, files stay, and the card says so. The second is so after you change the directory: Mattermost
goes on using the old one until it is restarted.

Copies of [pictures from other sites](pictures.md#what-is-kept-and-for-how-long) that no message shows any
more go once the night's runs are done, whatever **Files of deleted messages** says.

## The settings

In **System Console > Plugins > Matty**, on the **Chat** tab, section **Database cleanup**:

| Setting | Default | What it does |
|---|---|---|
| Remove deleted messages from the database | off | Switches it on. Switching it off and on again starts the first 24 hours again, and switching it off stops a run under way. |
| Keep deleted messages for (days) | 7 | Counted from the delete. At least 1; blank or 0 is the default, 7. Lowering it starts the first 24 hours again. |
| What is removed | | The card: when the next run is and how many messages it removes, what is left alone, and the last ten runs. It changes nothing by itself. |

It shares three settings with [History cleanup](history.md#the-settings), and goes by them whether or not
that is switched on: **Files of deleted messages**, **Hour to run** and **Time zone**.

**Why keep them for some days?** A phone or a computer that was offline asks Mattermost what has changed
since. It learns that a message was deleted from the deleted message itself. Once that is gone from the
database, a device that has been away for longer may go on showing its copy. A week is
enough for most of them; one day is the least.

It needs Mattermost on **PostgreSQL**. On any other database nothing is removed, and the card says so.

## The nightly run

- It starts at the hour, on one server of a cluster, and lasts at most two hours. Where it stops, the next
  night finds what is left. It starts no sooner than 15 minutes after the plugin does, by when a server that
  has just started has set its clock right.
- It works in batches of 200. Each locks its messages, holds them to every rule above again, and removes them
  with all that hangs on them, or nothing at all. That holds when the plugin or the server stops in the middle
  of one, too. The files and the older versions come after all the messages, in batches of their own.
- A message that cannot be removed, or that somebody is changing at that moment, is left for the next night,
  and the others go on without it. After 20 failures of the database in a row the run stops. When something
  else, such as maintenance of the database, holds a whole table, the run waits for it, for about two minutes
  at most.
- If the job has not looked for more than a day, the first 24 hours start again. The server was off, or its
  clock has jumped ahead, and then a message deleted yesterday looks long gone. A run stops when the clock is set back.
- A run that was cut off, by a crash or a restart, is in the log all the same, with how far it had come.

The space in the database is used again for new messages. The database's files do not get smaller by
themselves: PostgreSQL gives space back to the disk only with `VACUUM FULL`, which locks each table while it
works and is not worth it for a nightly trickle.

## Who is told

- **The card** shows the last ten runs, with the reasons for whatever failed. The last 100 are kept.
- **[ntfy](ntfy.md)**: one notice a night for this and History cleanup together, once both are done, when
  ntfy is set up and **Tell of the nightly cleanups** is on. It says how many messages, file records and
  files went, how much space that freed on the disk, how many copies of pictures from other sites went
  with them, and whether anything failed. It names no message, channel or person.
- **The system admins** get a direct message from the plugin's bot after a night on which something failed,
  and not again until a night has gone well.
- **The logs**: one line for each run in the server log, "Deleted messages were removed from the database",
  and the event `mattyDatabaseCleanup` in Mattermost's audit log, where that is set up.

## Coming from a script of your own

1. Switch this on, and set the days. Read the card.
2. After the first night, look at the card: the run is listed there with what it removed. It also sweeps up
   what the script left behind.
3. Take your script out of cron. Until then the two do not harm each other, but a script that knows nothing
   of the days above or of pinned messages goes on removing what this keeps.

## The route

`GET /plugins/ceo.villa.matty/api/v1/admin/purge` is what the card reads: for system admins only, and only
with `X-Requested-With: XMLHttpRequest` (403 without either). See the
[contract](../contract/README.md#database-cleanup).

## How it writes to the database

The plugin API has no call that removes a message for good, so this part of the plugin changes Mattermost's
tables with SQL, through Mattermost's own connection to the database. It writes only while it is switched on.
One other part does the same and has nothing to do with this switch: what removes the chat of a stream, or
messages in that of a 24/7 channel, described [below](#the-chat-of-a-stream). A removal is given up after a
minute, and after 0.4 seconds of waiting for somebody else's lock, so that it holds nobody up; a message that
somebody else has locked it does not wait for at all. It reads ids, times and file paths, never the text of a
message.

That connection is one that Mattermost lends the plugin and uses again itself. So the plugin never opens a
transaction on it, which would stay open if the plugin ended there: each step is a single message to the
database, which PostgreSQL carries out whole or not at all. The only values in such a message are numbers, and
ids that the database gave, quoted. When the plugin is stopped, it has the database break off the step under
way and waits for its end. If the plugin crashes or is killed while it reads, the next few things Mattermost
does on that connection may fail.

The tables: Posts, FileInfo, Threads, ThreadMemberships, Reactions, PostAcknowledgements, PostsPriority,
PersistentNotifications, PostReminders, Preferences (only the "saved" marks), Translations, PropertyValues,
TemporaryPosts and ReadReceipts, the ones that this version of Mattermost has. It also reads PropertyGroups
and ChannelBookmarks.

### The chat of a stream

When a stream is over, its [chat](panel.md#chatting-with-a-stream) is removed the same way, whether Database
cleanup is on or off: first the messages with everything in the tables above that hangs on them, then the
channel. That is one channel, which the plugin made itself for that stream and wrote down before it made it.
Each statement asks for its id, its random name, who made it and that it is archived, and removes nothing when
one of them is different. Beside the tables above these are Channels, ChannelMembers, ChannelMemberHistory,
SidebarChannels, Drafts, ScheduledPosts, ChannelBookmarks, ChannelJoinRequests, ChannelGuards,
RetentionPoliciesChannels, PostDeliveryTrackingChannels, RecapChannels, Views, IncomingWebhooks,
OutgoingWebhooks and PublicChannels, the ones that this version of Mattermost has, and in each only the rows
about that one channel.

Where [the messages of 24/7 channels' chats are deleted after 24 hours](panel.md#the-chat-of-a-247-channel), each
goes the same way by itself: Mattermost marks it deleted, and then every message of that chat that is marked so
and was sent more than 24 hours ago goes with all that hangs on it. The channel stays. Those statements ask for
the same id, random name and maker, and not that the channel is archived.

It removes nothing where nobody has written beside a stream. To have none of it, switch **Chat with streams**
off, in **System Console > Plugins > Matty > Panel**: no new chat begins, and the ones that are there go when
their streams end, or message by message.

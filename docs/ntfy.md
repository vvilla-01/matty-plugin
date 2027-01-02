[The Matty Plugin manual](README.md)

# Notices to ntfy

[ntfy](https://ntfy.sh) shows notices on phones and computers. You run its server yourself or use a
public one, and everybody who follows a **topic** there gets what is sent to it.

With this on, the plugin sends what your server has to tell its admins to a topic of the ntfy server
you enter: a new version is out, voice has lost its connection, the disk is nearly full. System admins
can also write a notice of their own, and send an announcement to ntfy as well as to its channels.

**It is off by default**, and then nothing is asked of any ntfy server, unless a system admin
[sends it a test](#sending-a-test).

This is not [push notifications](push.md), which tell people of their messages in Matty and may go
through ntfy too. The two know nothing of each other and share no setting.

## Setting it up

1. **Make an account for it on the ntfy server**, one that may only write to its topics. On a server
   of your own:

   ```
   ntfy user add matty
   ntfy access matty server write-only
   ntfy access matty members write-only
   ntfy token add matty
   ```

   The last one shows the access token, which begins with `tk_`.
2. In **System Console > Plugins > Matty**, tab **Notifications**, section **ntfy**, switch on **Send notices
   to ntfy** and enter the server's address, the topic and the access token. A token that is already
   in `/etc/ntfy/credentials.conf` on the Mattermost server [is found by itself](#replacing-the-access-token-from-a-script).
3. Follow the topic in the ntfy app on your phone.
4. Press **Send a test**, under those settings, and save once it is on your phone.

Pick a topic that only admins may read. On a server that lets anybody read, such as ntfy.sh without an
account of your own, the topic's name is all that keeps others out, so make it hard to guess.

## Sending a test

**Send a test**, under **Test these settings**, sends a notice to the topic, and to the one for announcements
where that is another, and says what ntfy answered. It takes what is on the page, so an address, a topic or a
token can be tried before it is saved, and before ntfy is switched on. Nothing is saved by it.

While there is a [file with the access token](#replacing-the-access-token-from-a-script), the test uses that one
and not the token entered in the settings. When a token is entered too, the answer to a test that worked says so.
When ntfy does not let the one from the file in, the answer names the file.

Everybody who follows a topic gets the test, so one of a topic that members follow goes to all of them.

Matty has the button too, in its own page with the plugin's settings: in Matty for Android from 0.1.46 and in
Matty Plasma from 0.44.0.

## What is told

Each kind has its own switch.

| Setting | Default | What is told |
|---|---|---|
| Tell of new versions | on | A newer Matty Plugin is out, which is only known while [Look for updates](updates.md) is on. This server runs another version of the plugin, or of Mattermost, than before. |
| Tell of trouble | on | Broadcast Box does not answer, the connection to Mumble is lost, the disk with Mattermost's files is nearly full, or the plugin's files [are not as released](security.md#signed-releases). |
| Tell of the nightly cleanups | on | How many old messages [History cleanup](history.md) deleted in a night, how many deleted ones [Database cleanup](database-cleanup.md) removed for good, how many files went, and whether anything went wrong. One notice for both, without a sound when all is well and there was little to do. |
| Tell of inactive accounts | on | How many [inactive accounts](inactive.md) had their password reset or were deactivated, or could not be. |
| Tell of every start | off | The plugin has started: with Mattermost, after an update, or after a crash. |

**Trouble** is told once it has lasted five minutes, so a restart next door is not, and again when it is
over, in the place of the first notice. The disk is nearly full with less than 5 % of it or 10 GB left,
whichever is less, and only a disk of the server's own is looked at. A server that is down cannot say so
itself. For that, have something else watch it. In a cluster, Broadcast Box and Mumble count as away only
when no server reaches them, and each server looks at its own disk and files.

The plugin's own notices hold numbers, versions and the name of your server, never a person's name or
anything people wrote. Tapping one opens the plugin's settings.

## Announcements

An [announcement](announcements.md) goes to ntfy too when **Also send it to ntfy** is ticked in its
editor. It goes out each time the announcement posts, once however many channels that is, with the card's
title, texts, fields and large picture, and tapping it opens the message in Mattermost. While **Remove the
previous copy when posting** is on, it takes the place of the one before it on the phone.

Give announcements a topic of their own under **Topic for announcements**, and everybody can follow that
one without seeing the admins' notices. Everybody who may read the topic gets the announcement, whichever
channels it posts in, private ones too.

A picture uploaded in the editor is at this server's address, so phones have to be able to reach it.

## Writing a notice

**Write a notice** on the card sends one of your own, at once and with no Save. It has a title, a message
in Markdown, a priority and a topic. **More options** has the rest of what ntfy can do:

- **Tags.** The name of an emoji, such as `warning`, shows as that emoji. Any other word shows as a tag.
- **Opens on a tap**, a link; **Picture or file**, by its address; and an **Icon**.
- **Up to three buttons.** One opens an address, copies a text (ntfy 2.17 and newer) or has the phone send
  a request. Everybody who may read the topic can read what a button does, the headers of its request
  included, so put no password there.
- **Send it at** a time from 10 seconds to 3 days ahead. ntfy keeps it until then, so it cannot also go by
  email or phone call, or not be kept.
- **Also by email or phone call**, where the ntfy server is set up for that.
- **Do not keep it** for phones that are away just now, and **do not pass it to Google's push service**.

What ntfy refuses, the card shows in ntfy's own words. Nothing is tried again by itself here: you are there
to see what came of it. When ntfy's answer never comes, the card says that the notice may have arrived all the
same. Press **Send** again then, and with ntfy 2.16 or newer it takes its own place on the phones. A file has to
be on the web already. The plugin uploads none.

**Take back**, after a second press, removes a notice from everybody's phone, and one that is still to go
out later never does. It needs ntfy 2.16 or newer. The ntfy app has to be new enough as well. Only the server
that took a notice can take it back, so after a change to another server the older ones have no such button.

## When ntfy cannot be reached

A notice is kept until ntfy has taken it. One that does not get through is tried again after 1, 2, 5, 10 and
then every 15 minutes, for a day, also over a restart, and one that comes late says when it was written. At
most 50 wait; the oldest are given up first. The card says since when nothing gets through and why, and
after an hour the plugin's bot tells the system admins once.

When only one of the two topics is wrong, or not open to the account, the notices for the other go out all the
same, and the card and the bot say which it is. A single notice that does not get through lets the others go
first.

Something ntfy will never take, such as a notice it calls invalid, is not tried again and is listed on the
card with the reason. Trouble whose notice waited a day in vain, or had to make room for others, is told
again if it is still there.

In a cluster one server sends each notice.

## Replacing the access token from a script

If a script replaces your ntfy tokens, let the plugin read the token from a file. The setting **File with the
access token**, which is under **Advanced** in the section, names `/etc/ntfy/credentials.conf` to begin with, and
the plugin uses that file as soon as it is there. Another file is entered in its place, by its whole path. On a
server whose settings were saved with 4.12.0 the setting can be empty, and stays so: enter the path there once.
Before going back to 4.12.0, empty it and save: with this path in it, 4.12.0 sends nothing.

The plugin reads the file for every notice, so a new token counts from the moment it is written: no save, no
restart, no Mattermost sign-in for the script. What could not be sent with the old token goes out with the new
one by itself.

The file holds the token alone, or a line `NTFY_TOKEN=tk_…` among others, with or without quotes:

```
NTFY_BASE="https://ntfy.example.com"
NTFY_TOKEN="tk_…"
```

Nothing else in it is used. The address is always the one in the settings, so it can be another than the file
has, such as the one on your own network. A script may write the file anew or change the line in place, as
`sed -i` does. Mattermost's own user account has to be able to read it and to look into its folder. To make one:

```
install -d -m 755 /etc/ntfy
install -m 640 -o root -g mattermost /dev/null /etc/ntfy/credentials.conf
printf 'NTFY_TOKEN="%s"\n' "$NEW_TOKEN" > /etc/ntfy/credentials.conf
```

From a Proxmox host, with Mattermost in container 120:

```
printf 'NTFY_TOKEN="%s"\n' "$NEW_TOKEN" | pct exec 120 -- sh -c 'cat > /etc/ntfy/credentials.conf'
```

This hands the token over on the standard input, so it is in no process list. In Docker, mount the folder
rather than the file, or a file that is replaced stays the old one inside. In a cluster every server needs
the file.

**The file's own name, or that of the folder it is in, has to have `ntfy` in it.** Another file is not opened, so
that nobody can use the setting to look around on the server or to take a token out of another program's file.

While there is a file, the **Access token** and **User name** settings are not used, so a file that cannot be
read shows on the card at once instead of an old token being tried. The card says what is wrong with the
file, and never what is in it. Only `/etc/ntfy/credentials.conf` may be missing, and those two settings count
then. It counts as missing too where the folder `/etc/ntfy` is closed to Mattermost's user account.

The token in the file goes to the ntfy server in the settings, whichever that is. If the file is for another
one, empty **File with the access token** before you send a test or switch ntfy on.

**Without a file**, a script can put the token in Mattermost's `config.json`, as `ntfytoken` under
`PluginSettings.Plugins["ceo.villa.matty"]`, and have it read again:

```
mmctl --local config reload
```

That needs [local mode](https://docs.mattermost.com/administration-guide/manage/mmctl-command-line-tool.html)
switched on, and does not work where Mattermost keeps its configuration in the database.

Give each service that writes to ntfy a token of its own. One that leaks can then be replaced alone.

## The settings

In **System Console > Plugins > Matty**, tab **Notifications**, section **ntfy**. **User name** and **File with the
access token** are under **Advanced** there.

| Setting | Default | What it does |
|---|---|---|
| Send notices to ntfy | off | Switches it on. Switching it off throws away what waits. |
| ntfy server | *(empty)* | Its address and nothing after it, such as `https://ntfy.example.com`. It may be on your own network. |
| Topic | *(empty)* | For the admins' notices. |
| Topic for announcements | *(empty)* | Empty is the topic above. |
| Access token | *(empty)* | Empty where the topic needs none, and not used while the file below is there. With a user name below it is that account's password. |
| User name | *(empty)* | Only for signing in with a password. |
| File with the access token | `/etc/ntfy/credentials.conf` | Used where the file is there. See [above](#replacing-the-access-token-from-a-script). |
| Test these settings | | See [Sending a test](#sending-a-test). |
| The five kinds | | See [What is told](#what-is-told). |
| Notices | | The card. |

A [settings backup](install.md#backing-the-settings-up) has all of it, the access token only with **Include the
passwords and keys** ticked. The names of the topics are in it either way.

## What is sent where

- **Only to the server you enter**, from the Mattermost server, never from a browser. A test goes to the one on
  the page, with the token there or the saved one, also before you save it. No redirect is
  followed and no proxy used, and the addresses other outgoing requests of the plugin may never reach, such
  as a cloud's metadata service, are refused here too. Your own network and this machine are allowed.
- **Over `http://` the access token and the notices can be read** by whoever is on the way. The card, the answer
  to a test that worked and the log say so unless ntfy runs on the same machine. Use `https://`, or a network you trust.
- **ntfy's server can read every notice**, and so can everybody who may read the topic. A phone may get them
  through Google's or Apple's push service, as the ntfy server is set up.
- **The access token** is kept with Mattermost's other settings, or in your file. It is never logged and
  never shown, in a settings backup only when you ask for the passwords and keys, and sent only to the ntfy
  server you entered, also when it comes from a file. After a change to another server, change the token too. An answer that repeats some of
  the token is not passed on to the card or the log, and an answer that sends the plugin elsewhere is named
  only when it is the same server's other address.
- **Kept in the plugin's store:** the notices that wait and why (`ntfy_outbox`), the titles of the last 30, or
  how one without a title begins (`ntfy_state`), and which versions and trouble were told (`ntfy_watch`).

## The routes

The settings page uses these, under `/plugins/ceo.villa.matty`. Each needs a system admin's session, and the `GET`
the header `X-Requested-With: XMLHttpRequest`. The [contract](../contract/README.md#notices-to-ntfy) has
their fields.

- `GET /api/v1/admin/ntfy`: how it stands, what waits and the last notices.
- `POST /api/v1/admin/ntfy/test` `{"changes"?}`: a test to each topic, with changes to the settings that are not
  saved.
- `POST /api/v1/admin/ntfy/send`: a notice.
- `POST /api/v1/admin/ntfy/retract` `{"id","topic"?}`: takes one back.

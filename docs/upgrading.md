[The Matty Plugin manual](README.md)

# Upgrading

## Upgrading to 4.17.0

4.17.0 goes with Matty 0.1.49 for Android and Matty Plasma 0.47.0, and needs Mattermost 12.2 as 4.16.0
does. Every setting keeps its name and its value, and nothing has to be saved again. Older versions of the
apps go on working, and any of the three can be updated first. An update ends no stream, but as with every
update, clips that are not published yet are lost.

**Different without anybody switching it on:**

- **Every live stream has a chat** under its picture, in Mattermost's web and desktop app at once, and in the Matty
  apps from the versions above. Twitch streams have Twitch's own and none here. A page that is open has it when it is
  next loaded again. Everybody who may watch a stream can read its chat, and whoever is watching can write. That
  includes people you let in only to watch, guests among them, and with **Let everybody in** on, every account that is
  not a guest or a bot. To have none of it, switch off **Chat with streams**, in **System Console > Plugins > Matty >
  Panel**. See [Chatting with a stream](panel.md#chatting-with-a-stream).
- **Tell people who stream.** The chat of their streams is on until they turn it off, for all of their own: with the
  switch at the top of the chat on their own stream, or with **Chat with your stream** in the link key's sheet. Matty
  0.1.48 and Matty Plasma 0.46.0 show neither the chat nor the switch. A stream that nobody has linked has a chat as
  well, and its streamer gets the switch by linking it.
- **The plugin makes a private channel for it**, called **Stream chat (temporary)**, with the first message that
  somebody writes. It has a random name, no members and no team, so nobody has it in a channel list, a search or their
  notifications, and the System Console doesn't list it. Mattermost's own integrity check names it as a channel without
  a team while it is there, which is meant.
- **The plugin removes that channel from Mattermost's database** about four minutes after the stream ended, with
  everything in it, also where **Database cleanup** is off. Until now that was the only part of the plugin that removed
  rows from Mattermost's tables. It takes nothing but a channel that it made itself. Backups made while the stream was on
  keep what was in it. See [How it writes to the database](database-cleanup.md#how-it-writes-to-the-database).

**No contract change.** Everything is an addition to revision 4: `chat` on a stream in the snapshot, the routes under
`/stream-chat`, `streamChat` in `GET /me` with `PUT /me/stream-chat`, and the event `stream_chat`.

**Going back to 4.16.0:** wait until nobody has streamed, and nobody has watched a
[24/7 channel](panel.md#247-channels), for about five minutes, with the plugin and Broadcast Box running. With a
**Refresh interval** of a minute or more, wait up to a quarter of an hour. 4.16.0 knows nothing of the chats, so one
that is still there stays in Mattermost's database, where no list or search shows it, until 4.17.0 is back and removes
it. Switching **Chat with streams** off doesn't remove it, it only puts it out of sight. Where somebody always
watches a 24/7 channel, clear **Broadcast Box URL**, save, and wait as long: the panel then has no streams, and every
chat ends. Put the address back after the change. Who turned the chat of their streams off still has it off with the
next upgrade.

## Upgrading to 4.16.0

4.16.0 goes with Matty 0.1.48 for Android and Matty Plasma 0.46.0, and needs Mattermost 12.2 as 4.15.0
does. Every setting keeps its name and its value, and nothing has to be saved again. Older versions of the
apps go on working, and any of the three can be updated first.

**Different without anybody switching it on:**

- **Plans asks when people are free**, no longer when they work: a week of mornings, afternoons and evenings to
  press. What people entered before is kept, and shows as the times in between. Ask whoever seemed busy at the
  wrong times to have a look at theirs: many had typed in the hours they are free. Older versions of the apps still
  ask for work hours until they are updated. See [When everyone's free](up-next.md#when-everyones-free).
- **A new achievement**, for adding free times, where **Give achievements** is on. Everybody who has theirs in gets it
  by itself soon after the upgrade, and everybody who sees their achievements sees that they added them, never what.
  Older versions of the apps show another coin for it until they are updated. See
  [Adding your free times](awards.md#adding-your-free-times).
- **A push server of your own on another port than 443** has to be listed when it is at this server's own public
  address, or at another machine in the same network (over IPv6, any machine of yours):
  `https://ntfy.example.com:8443`, say. Add it with its port under **Push servers on your own network**,
  `ntfy.example.com:8443`; until then its phones read as failing. One at port 443 works as before. See
  [Your own push server, and the list](push.md#your-own-push-server-and-the-list).
- **History cleanup** starts no run in the first 15 minutes after a start. It waits a day when the server was off, or
  its clock moved, for more than a day. After more than a week its confirmation is void: the admin who confirmed gets
  a message, and an admin has to count and confirm again. A run stops when the clock is set back to before it. The
  upgrade itself voids nothing. See [The nightly run](history.md#the-nightly-run).
- **A stream whose name on Broadcast Box has a space at an end**, or `Bearer ` in front, is left out of the panel, and
  the server log says so. Give it another name on Broadcast Box.

**New:**

- **Streams and bearer tokens**, on the Access card for system admins while **Broadcast Box admin token** is entered,
  and in both apps from the versions above. It lists everybody who has a stream. **Take over** has the plugin look
  after a token you set up by hand: the stream keeps its name, its hours, its clips and the token in its owner's OBS,
  and from then on the token is replaced when its owner's password changes. **Reset token** gives somebody a new one,
  which no admin is shown. There is no button to undo a take-over, so look through the list first, and enter streams
  that run by themselves under **24/7 stream keys** before it. See
  [Taking over streams you set up by hand](unlocking.md#taking-over-streams-you-set-up-by-hand).
- **Matty Plasma connects Twitch, Steam and Hytale accounts**, from 0.46.0, in each person's own browser. Nothing has
  to be registered anew with Twitch or Hytale.

**No contract change.** Everything is an addition to revision 4: `people` in `GET /admin/publish-keys` with its
`take-over` and `reset`, `returnTo` in the three `app-connect` routes, and the achievement `freetimes` with the unit
`once`.

**Going back to 4.15.0:** nothing has to be switched off or emptied first.

- **Streams you took over** stay taken over: their owners see the token, and it is replaced after a new password. Only
  the list with Take over and Reset token is gone.
- **Free times** stay, and 4.15.0 shows them the other way round, as the hours somebody works. They count as before, so
  nobody has to change them there.
- **The achievement for free times** isn't shown, and is back with the next upgrade.
- **History cleanup** no longer waits after the server was off. A confirmation that 4.16.0 voided stays void. After
  more than a day on 4.15.0 the next upgrade waits a day before it deletes, and after more than a week it asks for a
  new count and confirmation.

## Upgrading to 4.15.0

4.15.0 goes with Matty 0.1.47 for Android and Matty Plasma 0.45.0, and needs Mattermost 12.2 as 4.14.0
does. Every setting keeps its name and its value, and nothing has to be saved again. Older versions of the
apps go on working, and any of the three can be updated first.

**Different without anybody switching it on:**

- **Every picture and GIF has a small mark** in the chat and in the GIF picker, for everybody who uses a browser
  or Mattermost's desktop app: a faint shield where it came from this server, and a yellow triangle where it came
  straight from another site, which then saw the address of whoever looked. A page that is open has it when it is
  next loaded again. Expect questions where Mattermost's image proxy is off, because every picture from another
  site has a triangle there. Matty for Android has it from 0.1.47 and Matty Plasma from 0.45.0. See
  [The mark on a picture](pictures.md#the-mark-on-a-picture).
- **A message with somebody's own bearer token anywhere in it** is refused, for people who are linked. Until now
  that was so only for a message that was nothing else. See
  [A token pasted in the wrong place](unlocking.md#a-token-pasted-in-the-wrong-place).
- **Streams with a dot in their name** play, and those with a name such as `adam` have their picture. The plugin
  handed such a name to Broadcast Box in a form that it misread.

**New, and off until an admin switches it on:**

- **Set up streaming** gives everybody but guests and bots a stream and a bearer token of their own with one
  button, in the panel and, from the versions above, in both apps. That unlocks the whole panel for them. The
  token is replaced within a minute of their password being reset or changed, and when an admin unlinks or
  deactivates them. Tokens you gave out by hand are never touched. It needs three things on Broadcast Box first,
  and a restart of it, which ends running streams: `FRONTEND_ADMIN_TOKEN`, `STREAM_PROFILE_POLICY=RESERVED`, and a
  folder for its profiles that outlives a restart. Then enter **Broadcast Box admin token** under **Streams**,
  **Broadcast Box**, and press **Check it**. The steps are under
  [Set up streaming](unlocking.md#set-up-streaming). Whoever an admin unlinked before this version can press the
  button too, as only an unlink from now on keeps somebody from it: press **Unlink** for them once more to keep them out.

**No contract change.** Everything is an addition to revision 4: `publishKey` in `GET /access` and `GET /me` with the
`/me/publish-key` routes, `GET /admin/publish-keys` with its `allow`, a `test` for Broadcast Box's admin token in the
settings, and `not_yours` from `POST /me/link`.

**Going back to 4.14.0:**

- **Set up streaming**: empty **Broadcast Box admin token** and save first. 4.14.0 does not know that it is a secret,
  and Mattermost then shows it to whoever may read its configuration. If that was forgotten, give Broadcast Box
  another one. Everybody who set up streaming stays linked, and their tokens go on working, but nobody can look at
  theirs any more, and 4.14.0 replaces none: not after a new password, and not when you unlink somebody. Remove such
  a token on Broadcast Box. With the next upgrade, and the admin token entered again, all of it is back, and the
  tokens of those whose password changed in between are replaced then.

## Upgrading to 4.14.0

4.14.0 goes with Matty 0.1.46 for Android and Matty Plasma 0.44.0, and needs Mattermost 12.2 as 4.13.0
does. Every setting keeps its name and its value, and nothing has to be saved again. Older versions of the
apps go on working, and any of the three can be updated first; the ready-made announcement below looks right
only in the new apps.

**Different without anybody switching it on:**

- **The GIF picker goes through your server**, so GIPHY no longer sees who searches: in browsers, in Matty from
  0.1.46 and in Matty Plasma from 0.44.0. A page that is open follows when it is next loaded again. Results and
  previews are kept for a while, up to 100 MB on disk. You can enter a GIPHY key of your own for everybody and
  choose the rating, under **Chat**, **GIF picker**. nginx needs no change. The server has to reach
  `api.giphy.com`, `media.giphy.com`, `media0.giphy.com` to `media4.giphy.com` and `i.giphy.com`, or nobody finds a
  GIF. Where `giphy.com` is among the sites to leave alone, nothing changes. GIPHY's rules forbid passing its API on
  and keeping it: to keep to them, switch **Load the GIF picker through this server** off. See
  [The GIF picker](pictures.md#the-gif-picker).
- **Announcements** start with a ready-made one, an advertisement for the Matty apps, once a month, on the first
  Saturday at 12:00, in Town Square of the oldest team. Where **Post announcements** is on, it posts by itself,
  for the first time on the first such Saturday at least 24 hours after the upgrade. If you don't want it, pause or
  delete it right after upgrading. Update the apps before that day: Matty Plasma 0.43.0 shows its two buttons as
  the text they are written in, and Matty 0.1.45 as links. See
  [The ready-made announcement](announcements.md#the-ready-made-announcement).
- **Two new achievements**, one for opening the official Matty for Android and one for the official Matty Plasma,
  where **Give achievements** is on and **Check the Matty app** isn't off. People who are linked, or let in by **Let
  everybody in**, get them by themselves soon after the upgrade, and everybody who sees their achievements sees
  that they use the app. Older versions of the apps show another coin for them until they are updated, and Matty
  Plasma earns its own from 0.44.0 on where no computer passes the check. See
  [Matty's official apps](awards.md#mattys-official-apps).
- **Plans** can say when everybody is free. Everybody who is linked, or let in by **Let everybody in**, can enter
  their work hours and holidays under **When everyone's free**. Nobody is counted before they do, and nobody else sees
  what they entered, admins included. There is nothing to set. See
  [When everyone's free](up-next.md#when-everyones-free).
- **Connected Twitch channels** show on profiles, in both apps, where **Show people live on Twitch** is on:
  everybody who can open the panel and may watch sees who connected which channel, live or not. Until now they
  showed only while somebody was live, so tell the people who connected one.
- **The soundboard** shows the wait on the sound you played, not in a bar of its own.

**New to use:** ntfy has **Test these settings** under the access token. It sends a test with what is entered,
before it is saved. Matty shows it from 0.1.46 and Matty Plasma from 0.44.0 on. See [ntfy](ntfy.md).

**No contract change.** Everything is an addition to revision 4: `gifSearch` in `GET /access` and `GET /me` with the
`/gifs/` routes, `freeTimes` in the snapshot with `GET /free-times` and `/me/hours`, `twitch` in `GET /accounts`, `earn`
in the `app` of `GET /access`, and `monthly` and `readyMade` in the announcements.

**Going back to 4.13.0:**

- **Announcements**: delete the ready-made one and the copies of it that were posted, and give every other monthly
  one another rhythm, before going back. 4.13.0 knows no month, so a monthly announcement stays in the list and
  never posts, and it has none of the ready-made one's pictures. Once deleted, that one doesn't come back with
  the next upgrade.
- **The GIF picker**: switch **Keep results and previews for a while** off and save first, which deletes the
  previews; 4.13.0 leaves them on the disk. If you entered a key of your own, empty **GIPHY API key** and save
  too: 4.13.0 does not know that it is a secret, and Mattermost then shows it to whoever may read its
  configuration. Afterwards, load open pages again: a GIF picker already used in them finds nothing until then.
- **Work hours and the two new achievements** stay stored, are not shown, and are back with the next upgrade.
  Unlinking somebody on 4.13.0 does not remove their work hours, so whoever wants theirs gone removes them first.

## Upgrading to 4.13.0

4.13.0 goes with Matty 0.1.45 for Android and Matty Plasma 0.43.0, and needs Mattermost 12.2 as 4.12.0
does. Every setting keeps its name and its value, and nothing has to be saved again. Older versions of the
apps go on working, with the new sounds too, and any of the three can be updated first.

**Different without anybody switching it on:**

- **Inactive accounts** go in two steps now, where an admin has switched this on: the password is reset after
  the days you had set, and the account is deactivated after 60, or after the days you had set if that is
  more. The plugin's bot warns the owner in a direct message 7 days before each. Accounts that are due
  already have those days from the warning. The first warnings go out within half an hour of the upgrade; for
  none, switch the feature off before upgrading. See [Inactive accounts](inactive.md).
- **ntfy's access token** comes from `/etc/ntfy/credentials.conf` where Mattermost can read that file and
  **File with the access token** was never changed, in place of the token or password in the settings. It
  goes to the ntfy server already entered, from the first notice after the upgrade. If the file is for
  another server, switch **Send notices to ntfy** off before upgrading, then empty that setting. Where it was
  saved empty it stays empty: enter the path once. See
  [Replacing the access token from a script](ntfy.md#replacing-the-access-token-from-a-script).
- **Pictures from other sites** are cleaned before they are kept: where a photo was taken, the camera and
  other hidden data go, and the copies have random names. The copies 4.12.0 made are removed at the first
  start, and each is fetched again when somebody next looks at it. One whose site no longer has it is gone. See
  [Hidden data and names](pictures.md#hidden-data-and-names).
- **GIFs from GIPHY** are kept and served as GIPHY's own WebP, about a third of the size. Where browsers get
  the copies as well, Matty Plasma up to 0.41.0 shows a link in place of these GIFs, so update it first. See
  [GIPHY](pictures.md#giphy).
- **The soundboard** keeps to the wait that is set, down to 1 second. If yours is set to 1 or 2 seconds, it was
  3 until now. The whole server may play more than 8 sounds a minute where the wait is under 7 seconds, up to 60
  with a wait of 1. New sounds are about a quarter smaller. Those already there stay as they are.
- **The panel emblem** under **Name and artwork** also shows large on the TV home of Matty Plasma 0.43.0.

**No contract change.** Everything is an addition to revision 4: `now` in the soundboard's answers and in
its event, `cooldownUntil` in that event, a name to save the file under on `GET /picture`, and more in
`GET /admin/inactive`.

**Going back to 4.12.0:**

- **Inactive accounts**: switch this off and save first. 4.12.0 knows one number of days and warns nobody:
  within half an hour it would erase the password of everybody past the days for the reset and deactivate
  them, also people whose warning named a later day. Switched on again there, it waits 24 hours first.
- **ntfy**: empty **File with the access token** and save first, and enter the token itself. 4.12.0 does not take
  `/etc/ntfy/credentials.conf`, and with that path in the setting it sends nothing at all.
- **Pictures from other sites**: the copies are removed and made again, with everything in their files.
- **The soundboard's wait** counts as 3 seconds again where it is set to less.

## Upgrading to 4.12.0

**Upgrade Mattermost to 12.2 first.** 4.12.0 does not start on anything older; 4.11.1 stays the release
for older servers. **Install** in 4.11.1, and in Matty up to 0.1.43 and Matty Plasma up to 0.41.0, does not
look at this: on an older server Mattermost takes the running plugin away and then refuses the new one. If
that happened, upload the 4.11.1 bundle again under **System Console > Plugins > Plugin Management**; no
setting is lost. From 4.12.0 on, **Install** says so before anything is touched.

4.12.0 goes with Matty 0.1.44 for Android and Matty Plasma 0.42.0. Every setting keeps its name and its
value, and nothing has to be saved again.

**Different without anybody switching it on:**

- **New clips are posted in the main chat**, in the name of whoever made them, from the first one published
  after the upgrade, also when it was made with an older Matty. To name another channel, or to switch it
  off: **Clips**, **Channel for new clips** and **Share new clips in the main chat**. See
  [New clips in the main chat](panel.md#new-clips-in-the-main-chat).
- **The settings page** has tabs from **Overview** to **Server**, a search, and shorter texts. The settings for
  talking from Matty have a section of their own, apart from **Mumble**.
- **Pictures are made as WebP**, which is smaller: previews of streams, pictures of clips, banners and still
  pictures behind names. What is already kept stays as it is. Matty Plasma up to 0.41.0 shows a plain row
  where somebody has set a new still picture behind their name, so update it too.
- **Photos in messages.** Matty 0.1.44 and Matty Plasma 0.42.0 send photos as WebP where Mattermost keeps
  its files on the local disk, and the plugin makes their previews again in their right colours. A message
  waits six seconds for that at the very most. See [Photos in messages](panel.md#photos-in-messages).

**New, and off until an admin switches it on:**

- **Database cleanup** removes deleted messages from the database for good, every night, and never a pinned
  one. There is no undo, and it needs PostgreSQL. It first runs a day after it is switched on. Once it
  runs, stop any script of your own that does the same. See [Database cleanup](database-cleanup.md).
- **Inactive accounts** deactivates accounts nobody has used for a number of days, and erases their
  passwords. See [Inactive accounts](inactive.md).
- **Pictures from other sites** keeps copies of the pictures and GIFs people post from other sites, so those
  sites see this server's address and not people's. Copies of pictures from other sites are removed once no
  message shows them any more. Matty from 0.1.44 and Matty Plasma from 0.42.0 use the copies by themselves;
  browsers need two more steps, and Mattermost's own image proxy only goes on once every Matty Plasma is
  newer than 0.41.0. See [Pictures from other sites](pictures.md).
- **ntfy** sends the admins' notices to an ntfy server: new versions, trouble, what the nightly cleanups did
  and who was deactivated. An announcement can go there as well. See [Notices to ntfy](ntfy.md).
- **Try AVIF for pictures (test)**, for finding out whether AVIF is worth moving to. See
  [Trying AVIF](panel.md#trying-avif).

**No contract change.** Everything is an addition to revision 4, among them `GET /picture`, `pictures` in
the snapshot, `clips.shareNew`, and `GET /admin/purge`, `/admin/inactive` and `/admin/ntfy`.

**Going back to 4.11.1**, which runs on Mattermost 12.2 as well:

- Switch **Keep copies of pictures from other sites** off first, which deletes the copies. 4.11.1 does not
  know them and leaves them on the disk.
- Remove ntfy's **Access token** and save first, or replace the token on the ntfy server afterwards: 4.11.1
  does not know that it is a secret, and Mattermost then shows it to whoever may read its configuration.
- Banners and still pictures behind names that were set on 4.12.0 are not shown. One that is taken down
  meanwhile comes back with the next upgrade, unless its `.webp` file is deleted from `banners/` or `looks/`
  under `ceo.villa.matty/` in the file storage directory.
- What was removed from the database does not come back, and accounts that were deactivated stay so.

## Upgrading to 4.11.1

4.11.1 goes with Matty 0.1.43 for Android. Nothing has to be set up, and either works with the
other's older versions as before.

- **A script that reads the System Console's routes** (`GET /api/v1/admin/…`) with a token has to send
  `X-Requested-With: XMLHttpRequest`; without it the answer is 403. The console, Matty for Android and
  Matty Plasma already do. Airtime, levels, the exports of the settings and of the history, a clip's
  video and picture and a channel's picture answer as before.
- **The Mumble server's certificate.** If the **Talking from Matty** card says the certificate is for
  another name, fill in **Name on the certificate** as it says. What passes and what is refused is
  unchanged. See [The Mumble server's certificate](voice.md#the-mumble-servers-certificate).
- **The picture behind a name** is only slightly softened now, so people can see what it is, and no
  picture or background colour is refused: a background that words can't be read on is drawn a bit
  darker or lighter instead. See [Profile looks](panel.md#profile-looks).
- **Links are matched to the exact name of a stream.** At the first start, what was kept under another
  spelling of the same name is carried over once.
- **Stream keys** longer than 256 characters, or with control characters in them, are not shown. Keys
  that can be linked are at most 100 characters.
- **Clips**: a picture that takes far more work to draw than its size suggests is refused, and a very
  long recording with a very high frame rate is cut shorter.
- **When Broadcast Box's list ends early**, the streams that were live stay on their cards for three
  reads, and the panel says that the list was not whole.
- **Airtime** keeps 1,000 streams, always with those that somebody has linked, that have a name or are
  24/7, and that are live. In a full table the ones with the fewest hours make room; the backup keeps
  the hours it had of them at the last start, and **Restore backup** brings back whoever has more hours
  than those who took their place. Before, a full table counted nobody new.
- **Twitch**: an admin's 24/7 mark stays with the person when they disconnect, and goes with the channel
  when it moves straight to somebody else. Only an admin takes it off, for one person at a time.
- **Connecting Twitch, Steam or Hytale from Matty for Android 0.1.43** works where Matty is signed in at
  the server's **Site URL**. At any other address of the same server Matty names the one to use.
  Accounts already connected stay connected.
- **Chat relayed from Mumble** shows its web addresses as plain links, without Mattermost's preview
  under them, and the address of a GIF as code, to be copied. See [voice.md](voice.md).
- **Voice over TCP** holds a bounded number of connections, and its card says when the port takes none.
  See [voice.md](voice.md).
- **At your reverse proxy**, a small limit on the size of a request to Broadcast Box's own API, other
  than the stream itself, is a good idea: see [security.md](security.md).
- **No contract change.** Revision 4 stays; `chosenBackground` in `GET /looks` is an addition.
- **Going back to 4.11.0**: people whose stream's name has an `İ` are locked until they link it once
  more (their hours are theirs then, there and after upgrading again). 24/7 marks kept for people who
  have disconnected are forgotten. A picture over a background that words can't be read on is not shown
  until 4.11.1 is back. What was chosen is kept.

## Upgrading to 4.11.0

4.11.0 is what the newer Matty for Android asks of the server. Nothing has to be set up.

- **Connecting Twitch from Matty.** In a Matty that has it, people connect their Twitch channel in the
  app's own sign-in window, as they already do for Steam and Hytale. There is nothing to switch on,
  and nothing more to register with Twitch. See [Twitch (optional)](up-next.md#twitch-optional).
- **Your stream and accounts in Matty.** The app shows people their own stream and connected accounts
  only on a server that can leave the stream key out of the answer (`GET /me?key=no`), so showing them
  never sends the key to the phone. The answer to linking a stream from Matty (`POST /me/link`) still
  carries it, as before, and Matty neither keeps nor shows it.
- **A plan is made once.** A phone or browser that lost the server's answer and asks again gets the plan
  it already has, instead of planning the stream twice.
- **No contract change.** `GET /me?key=no`, `POST /twitch/app-connect` and `POST /twitch/app-finish`
  are additions to revision 4. `contract/README.md` also describes routes that were there before:
  making clips, the soundboard, looking titles up, and most of the ones for system admins.
- **Going back to 4.10.0**: Matty no longer connects Twitch, and no longer shows people their own
  stream and accounts.

## Upgrading to 4.10.0

4.10.0 checks the Mumble server's certificate, and gives clips without a picture one. Nothing
is refused until an admin says so, so voice goes on as it did.

- **Check the Mumble server's certificate** (**Mumble**, **Check, and show the result**) and **Name on
  the certificate** (blank: the host under **Mumble server**). Once the **Talking from Matty** card
  says the certificate passed, choose **Check, and refuse a server that fails**. See
  [The Mumble server's certificate](voice.md#the-mumble-servers-certificate).
- **Settings from Matty Plasma.** System admins can read and change these settings in a Matty Plasma
  that has the page, under **Server admin**, as well as in the System Console. Nothing to switch on.
  See [Settings from Matty](security.md#settings-from-matty).
- **Every clip gets a picture.** The server now makes the picture of a clip that has none from the
  clip's own video, old clips included: ten clips a minute, starting within a minute or so of the
  upgrade. Nobody has to open Clips for it, as in 4.9.0. A picture an admin removed stays removed.
  See [Clips and voting](panel.md#clips-and-voting).
- **No contract change.** `certificate` in `GET /admin/voice` and `/admin/settings/form` are additions
  to revision 4.
- **Going back to 4.9.0** takes any certificate again.

## Upgrading to 4.9.0

4.9.0 lets the app check take Matty Plasma, the Linux desktop app. Every new setting is off until an
admin sets it, and until then the server does what 4.8.0 did.

- **Matty on computers** and **Approved computers** (**App check**, no computer passes). See
  [Matty on computers](security.md#matty-on-computers).
- **Refuse browsers and other programs** (**App check**, off). Closes the web panel. See
  [Browsers and other programs](security.md#browsers-and-other-programs).
- **Clip pictures without black.** A new clip's picture fills its box and is never a black frame,
  and black bars that are part of the video are cropped away. Within about ten minutes of the
  upgrade the server crops the pictures of clips it already has, and takes all-black ones off their
  clips. To give old clips with no picture one, a linked system admin opens Clips in the web panel
  and leaves it open for a moment. See [Clips and voting](panel.md#clips-and-voting).
- **No contract change.** Everything is an addition to revision 4 (`contract/README.md`, "On a
  computer").
- **Going back to 4.8.0** refuses every computer again while the check refuses.

## Upgrading to 4.8.0

4.8.0 adds announcements, a history cleanup, levels, colours and a picture behind people's names,
letting everybody in, the WHIP address and voice over TCP, and goes with Matty 0.1.40. Every new
setting is off or blank until an admin sets it, and until then the server does what 4.7.0 did,
apart from steadier voice joins, names that follow Teammate Name Display and the two players
sharing the panel (below).

- **Announcements** (**Announcements**, **Post announcements**, off). Posts by the bot, once or on
  a schedule, with a card under the message, made by system admins on the card below the switch.
  See [Announcements](announcements.md).
- **History cleanup** (**History cleanup**, **Delete old messages**, off). Deletes messages older
  than a number of days every night, pinned messages kept, once an admin has counted and confirmed.
  There is no undo, and it needs PostgreSQL. See [History cleanup](history.md).
- **Levels** (**Levels**, **Let people earn levels by chatting**, off). Messages in channels earn XP,
  "Lv N" shows beside names, a rank card on profiles and a Chat board on the Trophies card. Posts by
  bots, the plugin's announcements included, never earn. See [Levels](awards.md#levels).
- **Profile looks** (**Profile looks**, **Let people choose their colours** and **Let people put a
  picture behind their name**, both off). Pictures behind names are kept on the server's disk, in
  `looks/` beside `banners/`, so they need Local file system storage. See
  [Profile looks](panel.md#profile-looks).
- **Let everybody in** (**Access**, off). While it is on, everybody signed in who is not a guest or
  a bot can use Matty without a token, as a member: watch, upvote clips, join plans and choose their
  own awards. Their votes and their watching count. See
  [Let everybody in](unlocking.md#let-everybody-in).
- **WHIP address for streaming software** (**Broadcast Box**, blank). The https address people paste
  into OBS, shown in the panel and in Matty to everybody who can open the panel. See
  [Where to stream to](panel.md#where-to-stream-to).
- **Also take voice over TCP** (**Mumble**, off). Phones that cannot reach the voice port over UDP
  use TCP on the same port number. Open that port for TCP as well. See
  [Voice over TCP](voice.md#voice-over-tcp).
- **Set the Mumble server's autoban.** Phones that join and try again can trip the Mumble server's
  autoban, which then bans this server's address for everybody. In the Mumble server's settings
  file (`mumble-server.ini` or `murmur.ini`), set `autobanSuccessfulConnections=false` and restart
  it. Then switch on **The voice server's autoban is off** (**Mumble**), and the **Talking from
  Matty** card says "The voice server’s autoban is marked as off, so Matty connects to it as often
  as people join." See [The autoban, and the two ways round it](voice.md#the-autoban-and-the-two-ways-round-it).
- **Voice joins are steadier.** A join waits for the Mumble server at most 15 seconds; a move it
  does not answer is a 503 the app tries again after 2 seconds; a phone that leaves says so as it
  closes its connection. See [Talking from Matty](voice.md#talking-from-matty).
- **Names follow Teammate Name Display.** Boards, medals and faces name people as Mattermost's posts
  do (**Site Configuration > Users and Teams > Teammate Name Display**).
- **Two players side by side.** A Broadcast Box stream and a Twitch stream share the panel's height,
  side by side on a wide panel and one above the other on a narrow one. In a short or phone-sized
  panel the pictures keep a usable size and the panel scrolls. See
  [Watching more than one stream](panel.md#watching-more-than-one-stream).
- **No contract change.** Everything is an addition to revision 4 (`contract/README.md`). Matty
  0.1.39 and older go on working, and members let in by **Let everybody in** read as `letIn` there.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.8.0-linux-amd64.tar.gz`.
- **Going back to 4.7.0** locks members out again and stops announcements, the cleanup and levels.
  What they kept stays in the plugin's store, and the pictures behind names on disk, unused, and
  4.8.0 finds them again.

## Upgrading to 4.7.0

4.7.0 can keep the three most upvoted clips past the retention, and goes with Matty 0.1.37, which
gives system admins an Admin page and stops staying connected in the background while push works.
The new setting is off until an admin turns it on, and until then the server does what 4.6.0 did.

- **Keep the 3 most upvoted clips** (**Clips**, off by default). While it is on, the three clips
  with the most thumbs up are not deleted when the retention runs out, for as long as they stay
  among the three. The panel, and Matty 0.1.37 and newer, show "Top 1" to "Top 3" on them and "Kept
  while in the top 3" where their time to go would be, and the clips list says "The 3 most upvoted
  clips are kept." A clip that drops out of the three, and every kept clip when the setting is
  turned off, is deleted 24 hours later or at its usual time, whichever comes last. Kept clips count
  toward the storage limit. The ranking is kept with the clips, in the plugin's key-value store, and
  is worked out again whenever the clips change and when the setting is saved. See [How long things
  are kept](panel.md#how-long-things-are-kept).
- **Matty's Admin page.** Matty 0.1.37 gives system admins an Admin page whose Matty Plugin card
  shows the running version and the newest release, with **Check now** and **Install**, through the
  same routes and limits as the card under **Look for updates**: nothing is looked up while that is
  off. Its other actions, on people's sessions, passwords, two-factor, accounts, roles and teams, go
  to Mattermost's own API with the admin's session, and Mattermost checks each one; none of them
  goes through the plugin. See [Plugin updates](updates.md).
- **Push and the background connection.** While push works for a server, Matty 0.1.37 stops
  staying connected to it in the background by itself and shows no notification for it. Nothing
  changes on the server. See [Push notifications](push.md).
- **No contract change.** It is an addition to revision 4: `GET /api/v1/clips` and
  `GET /api/v1/clips/cards` give a kept clip its rank in `top` and `expiresAt` `0`, and the
  snapshot's clips say `keepTop` while the setting is on (`contract/README.md`). Matty 0.1.36 and
  older already read `expiresAt` `0` as a clip that does not expire, and show a kept clip without
  its badge.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.7.0-linux-amd64.tar.gz`.
- **Going back.** Going back to 4.6.0 or older deletes kept clips that are past the retention, at
  the next sweep.

## Upgrading to 4.6.0

4.6.0 can note when people were last on Mattermost for Matty, lets phones play Twitch streams inside
Matty, keeps one broken row of the birthday list from stopping everybody else's birthday, and lets
people set their profile banner from the web panel. Each new setting is off until an admin turns it
on, and until then the server does what 4.5.0 did, but for the birthday list and the panel.

- **Show when people were last on** (**Access**, off by default). While it is on, this server notes
  when each person was last connected to Mattermost, from any app, and Matty 0.1.36 and newer show
  it on their profile as "Last online", also for people who set themselves to appear offline.
  Everybody signed in who is not a guest can see it. It counts from when it is turned on, or the
  plugin starts: somebody already connected then is noted at their next connection, post, or use of
  the panel or Matty. It is kept in the plugin's key-value store as
  `seen_<user id>`, to the minute, written at most every five minutes a person by each node, so two
  nodes may differ by up to five minutes, and deleted when an account is deactivated. See
  [Last online](security.md#last-online).
- **Twitch inside Matty on a phone.** With **Play Twitch streams inside Matty** on, Matty 0.1.36 and
  newer play a Twitch stream inside the app when somebody taps it: the phone opens a page of this
  server, `/plugins/ceo.villa.matty/api/v1/twitch/player`, which holds Twitch's player and nothing
  else, and then reaches `player.twitch.tv` and the hosts Twitch's player uses. Only while the
  switch is on and somebody taps a Twitch stream. Its ticket lasts two minutes and keeps nothing on
  the server. The page names the Site URL's host to Twitch, so the Site URL must be what phones
  reach this server by. Matty opens the stream on Twitch, outside the app, while the switch is off,
  while the Site URL is one Twitch's player refuses, for somebody who has neither unlocked the panel
  nor been let in to watch, and when the phone reached this server under another name than the Site
  URL's. See
  [Watching inside the panel](up-next.md#watching-inside-the-panel).
- **One broken birthday row no longer stops the list.** A row with no name, no `MM-DD` date, or
  neither a username nor a parent is skipped, with one warning a day in the server log naming its
  place and why, and everybody else is greeted. The card in **Birthdays** says which rows are
  skipped and why. Choosing **A child** for a row now shows its parents field at once, and the field
  keeps commas and spaces as they are typed. A list that is not JSON, or has more than 500 rows,
  still stops every birthday, as before. See [Birthdays](voice.md#birthdays).
- **The panel.** The clips' thumbs up is larger and drawn as a button in the theme's accent, on the
  picture's corner in the grid, beside the title in the viewer, and on a shared clip's card; the
  Playing line shows one entry per game, the game and who plays it; and the link key's sheet has
  **Profile banner**, where somebody linked sets, adjusts or removes their banner. People let in to
  watch set theirs in Matty. See [The footer bar](panel.md#the-footer-bar).
- **No contract change.** It is an addition to revision 4: `GET /access` says `lastSeen`, to people
  who are not guests, while last online is on, and `GET /api/v1/people/seen`, `POST /api/v1/twitch/watch` and
  `GET /api/v1/twitch/player` are new; the clip download's routes are listed in the contract now
  (`contract/README.md`). Matty gates what is new on the plugin's version, 4.6.0, so Matty 0.1.35
  and older keep working as they did.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.6.0-linux-amd64.tar.gz`.
- **Going back to 4.5.0** stops noting and answering last online, and the kept `seen_` keys stay in
  the store unused; phones open Twitch streams on Twitch again; and one broken birthday row stops
  the whole list again.

## Upgrading to 4.5.0

4.5.0 can take the latest release of Matty as its minimum, so that the minimum follows each new
release without anybody typing it in, and, with the app check refusing, holds the minimum to what
each phone proved rather than to what the app says of itself. A minimum already set stays as it
was, and nothing is asked of GitHub for Matty's releases until an admin chooses the latest release.

- **Minimum Matty version is a choice now**: **No minimum**, **The latest release of Matty**, or
  **This version or newer** with a box for the version. A version or a blank already saved shows as
  that choice. The setting keeps `""`, `latest` or the version, in the same key.
- **The latest release asks GitHub.** With it chosen, and only then, the server asks
  `api.github.com` for Matty's newest release: once a day, once when the choice is saved, once at a
  start while no version is known yet, and on **Check now** under **Results**, at most once a minute
  for the whole server, whatever **Look for updates** says. A firewall that limits what the
  Mattermost server may reach must let it reach `api.github.com` on port 443 for this. Until the
  first answer no minimum is in force; when a look fails, the version known stays, and **Results**
  says what went wrong. Every new release becomes the minimum as soon as the server sees it, so a
  Matty not yet updated to it is refused until it is, and Matty 0.1.32 and newer show their update
  page. See [A minimum Matty version](security.md#a-minimum-matty-version).
- **With Check, and refuse a Matty that fails, the minimum goes by what the phone proved.** The
  server keeps the version each Matty said as it proved itself with its verdict, and a session that
  proved an older version than the minimum is refused until its Matty proves itself again; an
  updated Matty does that at once. With the check at **Off** or **Check, and show the result**, the
  minimum goes by what each Matty says of itself, and **Results** says so.
- **Every Matty proves itself once more after the upgrade**, while **Check the Matty app** is not
  **Off**, since the passes 4.4.0 kept carry no version. It does so by itself the next time it asks
  the server; until then **Results** shows its pass as **No longer accepted**, and with refusing on
  it is refused for the moment that takes.
- **Results** says the minimum in force and where it comes from, when the server last looked for
  the latest release and what went wrong, and what the minimum goes by; each sign-in's row shows
  the version proved beside the version code, as "Matty 0.1.33 (34)".
- **No contract change.** It is an addition to revision 4: with the check at `require` and a
  minimum in force, `app_unverified` also refuses a session whose verdict carries an older version
  than the minimum, or none, and `GET /access` and `GET /me` then say `none` to its Matty when that
  Matty says a version that meets the minimum; `GET /admin/appcheck` gains `minimumFrom`, `latest`,
  `byWord` and each session's `said`, and `POST /admin/appcheck/latest` looks at once
  (`contract/README.md`, "The app check" and "A minimum Matty"). Matty needs no change: it already
  reads `app.minimum`, closes a server on `app_outdated`, and proves itself again when its verdict
  no longer counts or its version code is not the verdict's.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.5.0-linux-amd64.tar.gz`.
- **Going back to 4.4.0** holds the minimum to what each Matty says of itself again; a minimum of
  `latest` counts as none there, which its **Results** says, and it asks GitHub nothing for Matty's
  releases.

## Upgrading to 4.4.0

4.4.0 can show only some of the Mumble server's channels, keeps a person's mute and deafen in step
with the Mumble server, can look on GitHub for its own new releases so that a system admin installs
one from the System Console or from Matty, and can turn away a Matty older than one an admin names. Each new setting is off
or blank until an admin sets it, and until then the plugin does what 4.3.0 did, the mute aside.

- **Mute and deafen hold on the Mumble server.** The Mumble server takes only so many of a person's
  own state messages (`messageburst`, 5 at once, then `messagelimit`, 1 a second) and drops the rest
  without a word, so joining or tapping quickly could leave somebody muted there while Matty showed
  them unmuted, and talking. The plugin now sends only what changes something, a second apart, sends
  again what the Mumble server did not take, and lets a person's voice up, and shows them talking,
  only once the Mumble server says they are unmuted. Mute and deafen are answered at once; a join or
  a move that changes the channel can take up to a second longer. Nothing needs changing on the
  Mumble server. See [Mute, deafen, and the Mumble server's
  limit](voice.md#mute-deafen-and-the-mumble-servers-limit).
- **New in the Mumble section: Channels to show** (blank: every channel, as before). One a line: a
  name shows every channel of that name, and a path such as `Gaming/Duo`, or `/Lobby` for the Lobby
  right under the root, shows that channel alone; a channel shown brings the channels under it.
  Somebody in another channel is not shown in voice, and nobody can join that channel from Matty,
  move there or play sounds into it; somebody a Mumble admin moves into one stays connected. The
  **Talking from Matty** card names every line that matches no channel, every line that matches
  more than one, with the channels it matches, and the lines that are not used: one longer than
  256 characters, and any after the 200th. See [Showing only some
  channels](voice.md#showing-only-some-channels).
- **A new section, Updates: Look for updates** (off: nothing is asked of GitHub about Matty Plugin's releases) and **Status**, a
  card with **Check now**. Switched on, the server looks on GitHub for a newer release once a day,
  once when it is switched on and on **Check now**, and tells the system admins of one, in the
  panel, in Matty and in one direct message from the bot. The
  plugin never installs anything: a system admin presses **Install** on the card, or in Matty 0.1.32,
  and the server downloads the bundle, checks its two signatures and every file, and hands what it
  checked to that admin's browser or Matty, which uploads it to Mattermost. **Install** needs this
  plugin to be a signed release, the release to have this server's platform's bundle, and Mattermost
  to take plugin uploads: **Enable Plugins** and **Enable Plugin Uploads** on, and **Require Plugin
  Signature** off. Installing restarts the plugin, which drops every phone in voice through Matty
  for a few seconds. While the setting is on the server reaches `api.github.com` on port 443, and
  `github.com` and `*.githubusercontent.com` when **Install** is pressed. See [Plugin
  updates](updates.md) and [What Install needs](updates.md#what-install-needs).
- **The releases on GitHub are full releases from 4.4.0**, not pre-releases, since GitHub's latest
  release, which the plugin looks for, leaves pre-releases out. This one is installed by hand: 4.3.0
  does not look for updates.
- **New in the App check section: Minimum Matty version** (blank: none). A Matty older than it, or
  whose version cannot be read, is refused by the plugin's API everywhere but the few places it needs
  to show why, and one in voice through this server is taken out of voice when the minimum comes into
  force or is raised. Matty 0.1.32 and newer then close this server with a page asking to update; Matty 0.1.31 and
  older lose streams, clips, voice and the rest of what they ask the plugin for. It does not stop the
  push notifications a Matty registered for before, and touches neither chat nor the web panel.
  Matty says its own version: a changed copy can say any version, or not say it is Matty at all, and
  then neither this nor the app check refuses it. A number above the newest Matty turns every Matty
  away. See [A minimum Matty version](security.md#a-minimum-matty-version).
- **Matty 0.1.32 is the app for 4.4.0**: it shows the Mumble server's word on the person's mute,
  shows system admins a newer release of the plugin on its Plugins screen, with **Install**, and
  closes a server whose minimum it is below until it is updated.
- **No contract change.** It is an addition to revision 4: `voice.channels` and `voice.people` hold
  only the channels shown and the people in them, and a join or a move to another channel is
  `404 not_found`; the data channel's `self` gains `selfMuted` and `selfDeafened`, and its `end`
  `off` also ends the session of a Matty below a minimum that comes into force; `app` in
  `GET /access` and `GET /me` gains `minimum`, with the refusal `app_outdated`; a system admin's
  `GET /access` gains `update` and their `GET /me` `updateAlert`; `POST /admin/update/bundle` hands
  a system admin's client the checked bundle; and the panel's cards have `GET /admin/update`,
  `POST /admin/update/check`, and `unmatched`, `several`, `tooLong` and `dropped` in `GET /admin/voice`
  (`contract/README.md`, "Voice", "Plugin updates" and "A minimum Matty"). It works with Matty
  0.1.28 to 0.1.32.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.4.0-linux-amd64.tar.gz`.
- **Going back to 4.3.0** shows every channel again, stops looking for updates and answers every
  Matty; the new settings stay, unused.
- **Coming from 4.2.0 or earlier?** Read [Upgrading to 4.3.0](#upgrading-to-430) as well, and on
  back to the version you are coming from.

## Upgrading to 4.3.0

4.3.0 shows the Mumble server's channels, and lets people **talk in them from the Matty app**:
Matty lists the channels in a team's channel list, as Discord lists its voice channels, and people
who may watch join one and talk from their phone, through this server. Talking is off until an
admin switches it on, and nothing else changes.

- **The panel's voice row is grouped by channel**, with deafened people marked, whatever the new
  switch says. See [Who is in voice](voice.md#who-is-in-voice).
- **New in the Mumble section**: **Let people talk from Matty** (off), **Voice port (UDP)** (8445),
  **Address for phones**, **The voice server's autoban is off** (off), and **Talking from Matty**, a
  card of how it stands. See [Talking from Matty](voice.md#talking-from-matty).
- **Switching it on opens a UDP port** on the Mattermost server, which the firewall must let phones
  reach, and needs the address phones reach this server at: the Site URL's host unless you set one.
  See [What the plugin touches](../LOCKDOWN.md#what-the-plugin-touches). It works on a single
  Mattermost server only, not in a cluster.
- **With it on, the server opens one more Mumble connection for each person talking**, named after
  their username with " (Matty)" after it, at most 8 in any two minutes, so that a Mumble server as
  it comes does not ban this server's address. See
  [The autoban, and the two ways round it](voice.md#the-autoban-and-the-two-ways-round-it).
- **The Matty app needs 0.1.31 or newer** to show the channels and talk. Every Matty from 0.1.27
  goes on working as it did.
- **No contract change.** It is an addition to revision 4: the snapshot's `voice` object gains
  `channels` and, for each person, `session`, `channel`, `deaf` and `phone`; `GET /access` gains
  `voice`; and there are the `/voice` routes, the data channel `voice`, `GET /admin/voice` and
  `voiceTalkAlert` in a system admin's `GET /me` (`contract/README.md`, "Voice"). It works with
  Matty 0.1.28 to 0.1.31.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.3.0-linux-amd64.tar.gz`.
- **Going back to 4.2.0** ends everybody's talking from Matty; the settings stay, unused.
- **Coming from 4.1.1 or earlier?** Read [Upgrading to 4.2.0](#upgrading-to-420) as well, and on
  back to the version you are coming from.

## Upgrading to 4.2.0

4.2.0 no longer takes over from VillaNET, the plugin Matty Plugin was before 4.0.0. Nothing else
changes.

- **A server still on VillaNET upgrades through 4.1.1 first.** Install Matty Plugin 4.1.1 and let it
  take over from VillaNET as its manual says, then upgrade to 4.2.0. 4.2.0 does not look for
  VillaNET, its settings, its records or its folder: enabled beside it, it starts as a fresh
  server would, with nothing of VillaNET's.
- **A server that already took over needs nothing.** What the takeover brought over stays where it
  is, and so does its record in the plugin's store. The card about it is no longer shown to system
  admins.
- **Links and posts made under VillaNET work as before**: clip and plan cards, and links naming
  `ceo.villa.villanet`, which the Matty app opens.
- **The contract stays revision 4.** The refusal `taking_over`, `takeoverAlert` in a system admin's
  `GET /me` and `/api/v1/admin/takeover` are gone from it (`contract/README.md`); nothing else
  moves. It works with Matty 0.1.28 and 0.1.29.
- **Nothing to move.** Upgrade as usual, with `ceo.villa.matty-4.2.0-linux-amd64.tar.gz`.
- **Coming from 4.1.0 or earlier?** Read [Upgrading to 4.1.1](#upgrading-to-411) as well, and on
  back to the version you are coming from.

## Upgrading to 4.1.1

4.1.1 changes how the server sends push notifications when a push server cannot take them at once.
Nothing else changes.

- **A check message answered `507` waits for the phone.** ntfy answers `507` for a phone whose ntfy
  has not connected yet. The check message is now tried again, for up to ten minutes, and the
  registration waits meanwhile, instead of reading as failing. See
  [When a phone registers](push.md#what-is-sent-where-and-who-sees-what).
- **A notification's push, and the push that takes a notification away, are tried for five
  minutes** when they may go through later: after 2, 10 and 60 seconds and then once a minute,
  instead of three more times within 72 seconds. Of the pushes waiting to be tried again, at most
  256 are one person's, besides check messages.
- **A `Retry-After` pauses the phone it answered for**, not the whole push server: with ntfy it is
  often one phone's own limit. The push server is paused only as
  [Limits](push.md#what-is-sent-where-and-who-sees-what) says: when two people's phones get such an
  answer for the first time, one after the other, with nothing delivered there in between.
- **Nothing to do.** No setting moves, and there is no contract change. Upgrade as usual, with
  `ceo.villa.matty-4.1.1-linux-amd64.tar.gz`. It works with Matty 0.1.28 and 0.1.29.
- **Coming from 4.0.0 or earlier?** Read [Upgrading to 4.1.0](#upgrading-to-410) as well, and on
  back to the version you are coming from.

## Upgrading to 4.1.0

4.1.0 adds **push notifications** for Matty: with them on, Matty notifies people through a
UnifiedPush app on their phone, such as ntfy, whenever Mattermost would notify them, without
keeping a connection to this server. Each push is end-to-end encrypted. They are off until an admin
switches them on, and nothing else changes.

- **A new section, Push notifications**, after **App check**: **Send push notifications to Matty**
  (off), **Push servers on your own network**, **Only the push servers listed above**, **Contact for
  push servers** and **Status**, a card of how many phones get pushes, by push server. See
  [Push notifications](push.md).
- **It needs Mattermost's own push notifications on**, in **System Console > Environment > Push
  Notification Server**: only then does Mattermost decide to push, and only then does the plugin
  hear of it. While the plugin's switch is on and Mattermost pushes to nobody, system admins are
  told so among the panel's alerts.
- **With the switch on, the server contacts push servers**: whichever ones people's UnifiedPush
  apps name, under the address rules in
  [What the plugin touches](../LOCKDOWN.md#what-the-plugin-touches). A firewall that limits what the
  Mattermost server may reach must let it reach them.
- **The Matty app needs 0.1.28 or newer** for push notifications. Every Matty from 0.1.27 goes on
  working as it did, and each person switches push notifications on in Matty for themselves.
- **No contract change.** It is an addition to revision 4: `push` in `GET /access`, the
  `/me/push` routes, `GET /admin/push` and `pushAlert` in a system admin's `GET /me`
  (`contract/README.md`, "Push notifications").
- **Nothing to move.** Upgrade as usual: in **System Console > Plugins > Plugin Management**, upload
  `ceo.villa.matty-4.1.0-linux-amd64.tar.gz` and let it replace 4.0.0. The plugin makes its push key
  on its first start.
- **Going back to 4.0.0** stops push notifications; Matty then says the server does not offer them.
  The registrations and the push key stay in the plugin's store, and are used again if 4.1.0 comes
  back: a registration whose session ended meanwhile is dropped once a check finds it so, and the
  rest lapse 90 days after they were last written.
- **Coming from VillaNET?** Upgrade through 4.1.1 first: see [Upgrading to 4.2.0](#upgrading-to-420).

## Upgrading to 4.0.0

4.0.0 is the release after VillaNET 3.8.0, under a new name and a new id: **Matty Plugin**,
`ceo.villa.matty`, which Mattermost lists as **Matty**. It is the companion plugin of the Matty app,
and on a fresh server it starts with nothing of anybody's community in it. On a server that ran
VillaNET it takes over from it and goes on as it was: the same name, banner and theme, the same
people unlocked, the same hours, awards, clips and plans.

Mattermost treats a new id as a new plugin, so 4.0.0 was not installed over 3.8.0 but beside it.
From an earlier 3.x, read the sections below back to your version as well: what they say each
release changed still holds.

What people notice:

- **The panel looks like part of Mattermost.** It follows the Mattermost theme each person uses:
  its ground, words, lines and accent are the theme's, and only LIVE keeps a red of its own. The
  player and the Live now cards have no red frames: a card has a thin grey line, and the ones you
  are watching carry a quiet WATCHING tag. The bar at the foot is the twin of Mattermost's own
  message box beside it, the same height, edges and colours. See [The panel](panel.md).
- **Everything else is as it was.** The panel is still called what it was called (VillaNET's name
  comes over with its settings), with the same banner, the same theme for everybody if it gave
  one, the same artwork, and everybody's links, let-ins, hours, medals, achievements, clips, plans,
  banners and connections.
- **The Matty app needs 0.1.27 or newer.** Earlier versions of the app talk only to
  `ceo.villa.villanet`, and once the takeover is done they no longer show the panel. Get the new
  app to your people at the same time.

Matty Plugin 4.0.0 to 4.1.1 take over from VillaNET when they are enabled beside it; 4.2.0 does
not. A server still on VillaNET follows the manual that comes with 4.1.1, then upgrades: see
[Upgrading to 4.2.0](#upgrading-to-420).

### New in 4.0.0, for an admin

- **Name**, first under **Name and artwork**: what people on this server see the panel called. A
  server that took over keeps VillaNET's name; a fresh one says Matty. The System Console goes on
  listing the plugin as Matty either way. See [Name and artwork](install.md#name-and-artwork).
- **App check**, a new section after **Access**: whether a phone's Matty is the official signed
  build, on Android's own word. **Check the Matty app** is on, as **Check, and show the result**,
  which refuses nobody, and **Results** lists each Matty's verdict under **Matty apps**. See
  [The app check](security.md#the-app-check).
- **A signed release.** The bundle carries the release's signatures, and the plugin says whether
  its own files are as signed: under **This plugin**, in **App check > Results**, and in a note
  to system admins in the panel when they are not, or when its folder holds files nobody signed.
  See [Signed releases](security.md#signed-releases).
- **The client contract is revision 4** (`contract/README.md`, "What changed in revision 4"):
  every route, event and share link carries the new id, and `X-VillaNET-Peek` is `X-Matty-Peek`.
  `GET /access`, `GET /me` and the `me` event carry `name`, the server's name for the plugin, and
  `artwork`, whether there is an emblem and a ghost. What somebody named in What's on? has the
  source `"panel"` where it was `"villanet"`, and the stream id in a WHEP answer is `stream` where it
  was `villanet`. Refusals and the posts of shared clips and plans use the server's name. A settings
  backup is of kind `matty-settings`, saved as `matty-settings.json` or
  `matty-settings-with-passwords.json` (a restore still takes VillaNET's), and the airtime export is
  `matty-airtime.json`. `bannerColor` in `GET /me` may be empty, meaning no colour was chosen.
  Revision 4 also adds `release` and `app` (`GET /release`, `POST /app/challenge` and the rest),
  which a client that does not read them can ignore. Every other route and field is as it was.

## Upgrading to 3.8.0

3.8.0 lets people choose the part of a picture their Matty banner shows, and changes nothing you
see in the panel or the System Console.

- **People choose what their banner shows** in Matty 0.1.25 and later. A still picture is cut on
  the phone, so only the chosen part is sent. An animated GIF is sent whole, as before, and the
  plugin keeps the part of it to show beside it: four numbers, which Matty uses wherever it draws
  the banner. Somebody can change that part of a GIF up to thirty times in ten minutes without
  sending the picture again.
- **Nothing to set, and nothing to move.** The part to show is kept in the picture's file name in
  `<File Storage directory>/ceo.villa.villanet/banners/`, so it goes wherever the picture goes:
  taking a banner away, by its owner or by a system admin, takes it too, and a new picture sent
  without one has none. Banners set before 3.8.0 keep showing the middle of the picture.
- **Going back to 3.7.x** keeps every banner that has no part chosen, which is every still picture
  Matty sent, since those are cut on the phone. A GIF whose part was chosen is not shown by 3.7.x,
  which does not read the name its file then has: its owner sets it again. 3.7.x does not see that
  file, so it stays on the disk, and taking a banner away on 3.7.x leaves it there too. Moving
  forward to 3.8.0 again shows that GIF once more, unless its owner set a newer banner meanwhile:
  a banner taken away while on 3.7.x, by its owner or by a system admin, must be taken away again
  after upgrading. To avoid that, delete the files with a part chosen before going back: their
  names have four more numbers after the version, as in `<user id>-<v>-0-3333-10000-3333.gif`.
- **No contract change.** It is an addition to revision 3: Matty 0.1.20 to 0.1.24 keep working as
  they did, and show the middle of every banner.
- **Coming from 3.7.2 or earlier?** Read [Upgrading to 3.7.3](#upgrading-to-373) as well, and on
  back to the version you are coming from.

## Upgrading to 3.7.3

3.7.3 mends **Back up** under **Backup** in the System Console. In Mattermost's desktop app, and
now and then in a browser, the download showed as cancelled at 0 B: the file was let go before
the app had started saving it. It is now kept until the save has had time to begin. Nothing else
changes.

- **Nothing to do.** No setting moves, and there is no contract change.
- **Coming from 3.7.1 or earlier?** Read [Upgrading to 3.7.2](#upgrading-to-372) as well, and on
  back to the version you are coming from.

## Upgrading to 3.7.2

3.7.2 takes real people's names, stream keys and dates of birth out of the plugin's built-in
settings. Nothing else changes, in the panel, in Matty or in what a saved setting does.

- **Stream names starts with the 24/7 channel alone.** Up to 3.7.1 its built-in value also named
  seven people's streams on the server VillaNET was written for. Now it is
  `villanet-watts = Alan Watts Chillstep`, the channel that **24/7 stream keys**, **Stream notes**,
  **24/7 channel achievements** and the shipped picture already set up. If Stream names was ever
  saved on your server, nothing changes. If it never was, the server ran on the built-in list, and
  now a stream that no Mattermost account owns and that only the old list named reads "Stream"
  and the first six characters of its handle wherever its name shows: its card, the **Recording
  now** list under **Clips → Clips on the server** in the System Console, and, once it airs
  again, the boards (until then the boards keep the name its hours were last recorded under). A
  stream linked to an account shows the account's name, as before. The server log says once a
  start when Stream names has never been saved.
- **To keep the names you had**, before upgrading: copy what **System Console → Plugins → VillaNET
  → Streams → Stream names** shows, or use **Backup → Back up** (the file carries the values in
  use, saved or not). After upgrading, paste the lines back into Stream names and save, or use
  **Backup → Restore…** with that file. Upgraded without either, type them in from your own
  notes, one `streamKey = Display Name` a line, such as `alice-stream = Alice`.
- **"Start from the old bot's list" fills in nobody.** The birthday list's starting list held real
  dates of birth and is now empty: the button still shows on an empty list, and pressing it says
  "0 people from the old bot’s list. Save the page to keep them." It never filled anything in by itself, so a list you saved is
  exactly as it was, and an empty one stays empty and posts nothing, as before. To put a list in,
  use **Add somebody**, or restore a settings backup that has it. A backup file restores only the
  settings it names, so one written by hand works too:
  `{"kind": "villanet-tv-settings", "version": 1, "settings": {"Birthdays": "[…the list's JSON…]"}}`.
- **Names that differ** shows a made-up example, `alice_ = alice`, in its empty box. It is only an
  example: it was never a value, and what you saved is untouched.
- **On a fresh install** the three look like this: Stream names holds the one 24/7 line above,
  Names that differ is empty with `alice_ = alice` greyed in it, and the birthday list says "Nobody
  on the list yet." over its button.
- **No contract change**, and the starting list's route answers `[]` in the same shape. Matty
  works as it did.
- **Coming from 3.7.0 or earlier?** Read [Upgrading to 3.7.1](#upgrading-to-371) as well, and on
  back to the version you are coming from.

## Upgrading to 3.7.1

3.7.1 fixes a fault in Clips recording, and changes nothing you see or set.

- **A recording no longer stops without a word after an internal error.** Since 3.7.0, a bug met
  while recording a stream is logged with its stack and recording starts again at the stream's
  next keyframe. In two places, ending a stretch of the recording and adding a frame to it, such a
  bug could instead leave the recording stuck for good: that stream's clips stopped, with no
  message, until the plugin was restarted. Now recording starts again as it should, and what was
  being cut from that stretch at that moment says "not enough of the stream is recorded yet"
  rather than coming out wrong. Nothing is different while no such bug happens.
- **No internal error in the background takes the plugin down any more.** A few background jobs
  (stopping a recorder, a game search's Steam or IGDB half, a shared title lookup, keeping a
  picture on disk or tidying them, the accounts update, letting go of an abandoned voice
  connection) now log such a bug and carry on, as the rest already did: a search answers from the
  other source or says it could not search just now, and nothing waits on it for good.
- **No contract change**, and nothing in the panel or the System Console. Matty works as it did.
- **Coming from 3.6.1 or earlier?** Read [Upgrading to 3.7.0](#upgrading-to-370) as well, and on
  back to the version you are coming from.

## Upgrading to 3.7.0

3.7.0 adds profile banners for Matty, and nothing you see in the panel.

- **People can give their profile a banner** in Matty 0.1.22 and later: a picture across the top of
  their profile, which everybody who opens it sees. A JPEG, a PNG or a GIF, and an animated GIF
  stays animated. Guest accounts and bots cannot set one. The panel shows nothing new.
- **Nothing to set.** The pictures are kept beside the clips, in
  `<File Storage directory>/ceo.villa.villanet/banners/`, one file a person: a new banner replaces
  the old one, and taking it away deletes the file (an old file the disk would not let go of is
  never served, and goes with that person's next change). Like Clips, this needs **File Storage System**
  set to **Local file system**; on any other, nobody can set a banner. They take at most 2 MB a
  person for a JPEG or a PNG and 8 MB for a GIF, so at most 8 MB times the number of people who
  have set one; somebody can set six in ten minutes.
- **A system admin can take anybody's banner away.** There is no button for it in the System
  Console yet: Matty offers it to a system admin on somebody's profile, and it is
  `DELETE /api/v1/admin/banner?user=<user id>`. A deactivated account keeps its banner, as it keeps
  its connections; one deleted from Mattermost leaves its file behind until an admin takes it away
  by its id.
- **A security pass, with nothing to set.** An animated GIF banner of more than 300 frames, or
  more than about 420 million pixels in all, is refused as any other picture that is not a banner.
  The server log warns once when the **Broadcast Box URL** is plain `http://` to another machine
  (see [Broadcast Box URL](install.md#broadcast-box-url)). Links and pictures typed in Mumble reach Mattermost
  as text. A bug that would have stopped the whole plugin now fails one request, or one pass of a
  loop, and is logged with its stack. The 24/7 channel pictures in the System Console no longer
  put the channel's stream key in an address.
- **No contract change.** It is an addition to revision 3, so Matty 0.1.20 and 0.1.21 keep working
  as they did, and show no banners.
- **Coming from 3.6.0 or earlier?** Read [Upgrading to 3.6.1](#upgrading-to-361) as well, and on
  back to the version you are coming from.

## Upgrading to 3.6.1

3.6.1 changes one line in Matty and nothing you see in the panel.

- **A movie or a show you tag reads under your name.** While you are live with a movie or a show
  picked or typed in What's on?, Matty's member list says "Streaming Quantum of Solace" under your
  name instead of "Live now", and it says so even if Steam reports a game for you at the same time:
  you have said what is on. A game in What's on? works as it did.
- **Nothing to set, and nothing stored changes.** Going back to 3.6.0 is installing its bundle
  again.
- **No contract change.** It is still revision 3, so Matty 0.1.20 and later show the new line as
  soon as the server has 3.6.1, with no update to the app.
- **Coming from 3.5.x or earlier?** Read [Upgrading to 3.6.0](#upgrading-to-360) as well, and on
  back to the version you are coming from.

## Upgrading to 3.6.0

3.6.0 changes nothing you see in the panel. It moves work to the server: which awards go beside
whose name is decided there once, the boards are read when somebody looks at them instead of being
sent to everybody, and a refusal always says why in the same form.

- **Install it before, or together with, Matty 0.1.20.** 3.6.0 speaks revision 3 of the client
  contract (`contract/README.md`): it takes three events and the boards out of what a client was
  sent, so the plugin and the app go out as a pair again. Matty 0.1.20 on an older VillaNET asks it
  nothing, and shows "VillaNET needs an update" where the panel would be. Matty 0.1.19 on 3.6.0
  goes on showing who is live and playing streams, says once that the server's VillaNET is newer
  than it knows, and shows no boards and no award rows until it is updated.
- **Nothing to set, and nothing stored changes.** There is no new setting, and nothing in the
  plugin's store is read or written differently, so going back to 3.5.0 is installing its bundle
  again.
- **Open browser tabs take the new panel by themselves** when the plugin is updated. A stream
  playing in one stops once, and can be started again.
- **The boards are a request of their own**, `GET /api/v1/boards`, open to every signed-in reader as
  the list of streams is. The list no longer carries the boards, the month medals, the fans, the
  achievements, anybody's choice of awards or a card's places on the boards. It carries what those
  come to (the awards beside each name and on each card) and one word that moves when the boards
  change. **Hours that only tick are no longer sent to anybody**: 3.5.0 sent the whole list to
  every connection once a minute while somebody was live.
- **One event, `me`, in place of three** (`access`, `twitch_link` and `account_link`). It still
  carries nothing, and still means "ask again who you are".
- **A playback request has to ask for the sound and the picture together.** `POST /api/v1/whep`
  answers `400 bad_offer` to an offer that does not have exactly one audio and one video section,
  each to receive. Both clients have always sent exactly that. Broadcast Box gives every viewer
  both, so it is only ever handed an offer that takes both.
- **Every refusal says why in the same form**: `{"error", "code"}`, and `retryAfterMs` with every
  "too often". The sentences on the lock screen are the server's now; they read as they did.
- **Coming from 3.4.x or earlier?** 3.6.0 carries everything 3.5.0 changed, so read
  [Upgrading to 3.5.0](#upgrading-to-350) as well, and on back to the version you are coming from.

## New in 3.6.0

- **Awards decided once, on the server.** What goes beside a name, a Live now card's badges and a
  profile's rows were worked out three times over, in the panel twice and in Matty once; the server
  now decides them and both clients draw what they are sent, so they can never disagree.
- **"Playing" or "Streaming", decided once.** `GET /api/v1/accounts` says in one line what each
  person is doing (`activity`): the game Steam reports, and whether their own stream is of that
  very game. Matty prints it; the panel does not show it yet.
- **A plan says when it is full, and a shared clip's card when the clip goes** (`full` on a plan,
  `expiresAt` on a card), and one clip can be asked for by itself (`GET /api/v1/clips/clip?id=`).
  Matty reads all three; the panel reads the card's.
- **Stand-ins for developing on one machine.** `build/fakebb` stands in for Steam and for Mumble
  as well as for Broadcast Box, and `make standin-linux` builds a plugin that asks the stand-in
  Steam. That build is never a release: it is made apart, says "standin" in its file name and its
  version, and refuses to start anywhere but where the Site URL is the machine it runs on.

## Upgrading to 3.5.0

3.5.0 changes nothing you see in the panel. It is about how the panel and the native app, Matty,
talk to the server: less often, and from one account of who is live.

- **Install it before, or together with, a Matty that asks for it.** From this version the plugin
  and the app are written to one client contract and released as a pair
  ([Native apps (Matty)](building.md#native-apps-matty); `contract/README.md`). A Matty built for 3.5.0 that
  meets an older VillaNET asks it nothing, and shows "VillaNET needs an update" where the panel
  would be. An older Matty keeps working with 3.5.0, with one exception: its **Unlink my stream**
  is refused ("Paste your bearer token first.") until the app is updated, because unlinking moved
  to its own request. Unlink from the web panel meanwhile.
- **Two requests changed their form**, for the panel and the app alike: a title search is now
  `POST /api/v1/media/search` with what to look for in its body (a `GET` there answers 405), and
  unlinking is `DELETE /api/v1/me/link` (a `POST` with no token answers 400). Nothing else that was
  there before is removed. If a reverse proxy in front of Mattermost lists methods per path, let
  `DELETE` through to `/plugins/ceo.villa.villanet/`.
- **Unlinking can no longer be refused for "too many attempts".** It had shared the meter of the
  Unlock button, so five mistyped tokens could lock somebody out of taking their link back for a
  quarter of an hour.
- **Open panels are told of changes less often while somebody streams.** The boards' hours tick on
  every check of Broadcast Box, and each tick used to send the whole snapshot to every connection:
  with one person live, every 15 seconds, to everybody, around the clock. Hours that only tick are
  now sent once a minute. A change of place on a board, a new viewer, a new stream and everything
  else still go out the moment they happen.
- **A game somebody starts on Steam shows about ten seconds sooner.** The notice that tells panels
  to read Steam statuses again used to wait ten seconds; the first change of a quiet spell is now
  told at once. There is still never more than one such notice in ten seconds.
- **Coming from 3.3.x or earlier?** 3.5.0 carries everything 3.4.0 changed, so read
  [Upgrading to 3.4.0](#upgrading-to-340) as well.

## New in 3.5.0

- **One account of who is live, in voice and wearing VillaNET's badge**, worked out once on the
  server and read by the panel and by Matty alike (the snapshot's `people`), so the two can never
  disagree about a red ring, a mic or a "Live now".
- **Answers that say "nothing has changed" in a few bytes.** `GET /api/v1/streams` and
  `GET /api/v1/accounts` answer a client that still holds the last answer with `304`.
- **`GET /api/v1/access`**: the one small question a player asks while it plays, in place of
  reading everything about the reader once a minute.
- **A written contract with the native app**, in `contract/`: what the server really answers, as
  files its own tests write and Matty's tests read, and what a client must do. See
  [Native apps (Matty)](building.md#native-apps-matty).

## Upgrading to 3.4.0

- **Nothing about Steam or Hytale happens until an admin switches it on.** **Show people's Steam
  status** and **Show people's Hytale names**, in the new **Steam** and **Hytale** sections of the
  settings, are off by default. Until then the server asks Steam and Hytale for nothing, no browser is
  sent to either, and nobody can connect. To use them, follow [Steam (optional)](up-next.md#steam-optional) and
  [Hytale (optional)](up-next.md#hytale-optional): Steam needs a Web API key made for this server's domain, and
  Hytale an application its staff approve, registered with VillaNET's Redirect URI.
- **The Twitch tool has left the footer bar.** Connecting and disconnecting Twitch are now on the
  **Twitch** row of **Connected accounts**, in the sheet the link key opens, which then reads **Your
  stream and accounts**. The row's mark is the same unaltered Glitch, and it says **Live now** in red
  while you are live on Twitch. Nothing else about Twitch changes: its switches, its connections and
  hours, its routes, what `/me` says about it and its `twitch_link` event are 3.3.0's. On a server
  with Twitch, Steam and Hytale all off, the link key's sheet is exactly 3.3.0's **Relink your
  stream**. See [The footer bar](panel.md#the-footer-bar).
- **The bar has five tools at most**, so a 304 px panel's stream title keeps a few of its words, the
  soundboard's speaker included, and the rule that left it only its pencil below 360 px is gone.
  "Stream title", small above it, is cut to the title's own width, so it never runs under the pencil.
- **Disconnecting from the lock screen and over WATCH ONLY is one line.** Somebody with only Twitch
  connected sees 3.3.0's **Disconnect Twitch**, unchanged. With Steam or Hytale as well, the line
  reads "Disconnect  Twitch · Steam · Hytale", naming what they have connected, and pressing a name
  turns the whole line into that service's own "Disconnect Steam? Press again" for four seconds. See
  [The lock screen](unlocking.md#the-lock-screen).
- **Profile popovers gain a Steam row and a Hytale row**, for people who can open the panel only:
  the first thing outside the panel that a locked reader does not get. See
  [Outside the panel](unlocking.md#outside-the-panel).
- **Routes, fields and events are added; none is changed or removed.** `GET /api/v1/accounts`
  (everybody's Steam status and Hytale names, for people who may watch);
  `POST /api/v1/{steam,hytale}/connect-ticket`, `…/app-connect` and `…/app-finish` (for linked
  people); `DELETE …/link` and `POST …/notice` (open to everybody); each service's Connect window
  and callback; and `/api/v1/admin/steam` and `/api/v1/admin/hytale` for the System Console. `/me`
  gains `steam` and `hytale`, and the WebSocket gains `accounts` and `account_link`. Today's Matty
  ignores all of it. See [Native apps (Matty)](building.md#native-apps-matty).
- **A settings backup carries the new settings.** The Steam Web API key and Hytale's Client Secret
  are secrets, left out unless you tick **Include the passwords and keys**. Who has connected which
  Steam or Hytale account stays in the plugin's store, and the file's `notIncluded` list names it.
- **Going back to 3.3.0** brings the Twitch tool back and leaves any Steam and Hytale connections in
  the plugin's store, unused and unseen, where 3.3.0 cannot delete them. Press **Delete all Steam
  data** and **Delete all Hytale data** first if they should not stay behind.
- **Coming from 3.2.x?** 3.4.0 carries everything 3.3.0 and 3.2.1 changed, so read
  [Upgrading to 3.3.0](#upgrading-to-330) as well, and from 3.2.0 or earlier the notes it points to.

## New in 3.4.0

- [Steam (optional)](up-next.md#steam-optional): people who have unlocked VillaNET can connect their Steam
  account, and everybody who can open the panel then sees their Steam name, whether Steam says they
  are online, busy or away, and the game they are playing, in their profile popover and, while they
  are in a game, on a **Playing** line under In voice.
- [Hytale (optional)](up-next.md#hytale-optional): people who have unlocked VillaNET can connect their Hytale
  account, and everybody who can open the panel sees the Hytale username they picked, with **Copy**,
  in their profile popover, so friends can find each other in-game. Hytale gives other apps nothing
  more: not whether somebody is playing, nor where.
- **Your stream and accounts**: the link key's sheet holds your stream, then **Connected accounts**,
  with Twitch, Steam and Hytale. See [The footer bar](panel.md#the-footer-bar).
- **One Disconnect line** on the lock screen and over WATCH ONLY, for everything somebody has
  connected; see [The lock screen](unlocking.md#the-lock-screen).
- **Steam connections** and **Hytale connections** in the System Console: where each service sends
  people back, whether it is set up, the last check, who has connected (with **Disconnect**, and
  **Disconnect and block**), who is blocked, and **Delete all**, all of it working whether or not the
  switch is on.
- [Native apps (Matty)](building.md#native-apps-matty): the documented API a native app such as Matty uses for
  all of this with its own session, connecting in the app's own sign-in window included.

## Upgrading to 3.3.0

- **Nothing to do.** 3.3.0 changes only how a clip plays in the panel and the System Console. No
  setting, route or stored document is added, changed or removed, and the server answers exactly as
  3.2.1's did; going back to 3.2.1 loses nothing.
- **Download has moved into the player.** With **Let people download clips** on, it is the arrow
  among the clip player's controls, not a pill after **Share**; what it says ("Preparing…", "Your
  download has started.", or why not) is on the line under the picture. Who may download, the
  streamers' switches and the ticket are 3.2.1's, unchanged; see
  [Downloading a clip](panel.md#downloading-a-clip).
- **The browser's own player is gone from clips**, and with it its menu: right-click on a clip has no
  **Save video as**. The System Console's **Watch** uses the new player too, still without Download.
- **A clip's timeline is the clip's own.** The browser's player showed the whole file, which starts
  on the keyframe before the clip's own start, so a 45-second clip opened at "0:01 / 0:46" and
  jumped back to its start when it ended. Now it reads "0:00 / 0:45", from the clip's exact start to
  its end, and stops there with **Replay**.
- **Coming from 3.2.0?** 3.3.0 carries everything 3.2.1 changed, so read
  [Upgrading to 3.2.1](#upgrading-to-321) as well: at its first start it deletes the biggest-fan
  opt-out list, and it adds **Let people download clips**, off. From 3.1.0 or earlier, read
  [Upgrading to 3.2.0](#upgrading-to-320) too.

## New in 3.3.0

- **Clips play in the same player as a live stream**, in the look chosen from three previews: the
  stream tile's frame and its line under the picture with the streamer's name and the time, the tile's
  controls over the picture while it is pointed at, a red scrubber along its bottom edge, **Replay**
  at the end, the tile's loading and "can't play" screens, and keys (Space or K, the arrows, M, F).
  See [Clips and voting](panel.md#clips-and-voting).
- **One Download, in the player**, in place of 3.2.1's pill.
- **Refusals under a clip are red.** Report's and Delete's "could not … just now" (and 3.2.1's
  Download refusals) were drawn in grey, like a neutral note.

## Upgrading to 3.2.1

- **Nobody can opt out of biggest fans any more.** At its first start, 3.2.1 deletes the list of
  people who had chosen not to be named (`fan_optouts` in the plugin's store), and its set-aside copy
  `quarantine_fan_optouts` if there is one, with a line in the server log saying how many people it
  held and naming nobody. Anybody whose hours 3.2.0 still owed a deletion has them taken out first.
  Everybody who had opted out is counted again **from now**, and only while **Show who is watching**
  is on, as before; what was deleted for them stays deleted. The switch in the Trophies card's **You**
  tab, the line in your own profile popover and the System Console's **Start biggest fans again** are
  gone. **Name each streamer's biggest fan** still switches the whole thing off for everybody. See
  [Biggest fans](awards.md#biggest-fans).
- **Downloads stay off until you switch them on.** The new **Let people download clips**, under
  **Clips**, is off, so nothing changes until an admin ticks it. With it on, linked people get a
  **Download** in the clip viewer, and every streamer gets a second switch in **Clips of your
  stream**, on until they turn it off. Every download is logged with who took which clip. See
  [Downloading a clip](panel.md#downloading-a-clip).
- **Two routes are new and two are gone.** `POST /api/v1/clips/download-ticket` and
  `GET /api/v1/clips/download` are for linked people only. `POST /api/v1/awards/fan` and
  `POST /api/v1/admin/fans/restart` now answer 404. `GET /api/v1/takebacks` answers only `sounds`;
  `GET /api/v1/awards/mine` no longer says `fanNamed` or `fansReadable`; `/me`'s `ledgerAlert` and the
  airtime status lose `fansOff`; and `/me`'s `clipsStreamer` gains `downloads` while downloads are
  allowed. A clip in `GET /api/v1/clips` says `canDownload`. Nothing in the panel needs anything from
  you for any of it.
- **A settings backup carries the new setting**, and its list of what it leaves out now names the
  streamers' download switches beside their clipping ones, and no longer names fan opt-outs.
- **Going back to 3.2.0** would forget the streamers' download switches, and would find no list of
  opt-outs, so nobody would be opted out.
- Upgrading from 3.1.0 or earlier? Read [Upgrading to 3.2.0](#upgrading-to-320) first: everything in
  it still applies, apart from the opt-out.

## New in 3.2.1

- **Clip downloads**, off unless an admin switches them on: a **Download** in the clip viewer for
  people who have linked their stream, never for people let in to watch, never on the cards shared
  in channels. The file is saved by the browser straight from this server, up to five minutes of
  clip, with a clean name such as `Dave - that jump - 2026-10-13 2105.mp4`. See
  [Downloading a clip](panel.md#downloading-a-clip).
- **A streamer's say over downloads**: **Let people download clips of my stream**, in **Clips of your
  stream**, which turns them off for every clip of their stream, those already made and every one to
  come, whatever the admin allows. See [For streamers](panel.md#for-streamers).
- **No biggest-fan opt-out.** See [Biggest fans](awards.md#biggest-fans).

## Upgrading to 3.2.0

- **Nothing beside anybody's name changes by itself.** Until somebody chooses otherwise in the
  Trophies card's new **You** tab, the badges beside their name are **Automatic**, which is exactly
  what 3.1.0 drew: the crown, this month's calendar, the Top Snooper's binoculars and the Best
  Clipper's clapperboard, whenever held. Biggest fan hearts, achievements and past months' medals
  show beside a name only when its owner picks them. See [Awards by your name](awards.md#awards-by-your-name).
- **VillaNET starts keeping who watched whom, for biggest fans.** **Name each streamer's biggest
  fan**, under **Airtime and awards**, is on by default. From the first refresh after 3.2.0 is
  enabled, and only while **Show who is watching** is on (when the Live now cards already show who
  is watching which stream), it keeps, all time, how many seconds each linked person has watched
  each linked streamer (`fans_totals` in the plugin's store). Nothing was ever recorded about this
  before, so everybody starts at zero, and nobody is named until they reach an hour. In 3.2.0
  anybody could choose not to be counted, which deleted what was counted for them; 3.2.1 takes that
  away. If you would rather not keep it at all, switch the setting off straight after enabling the
  plugin; with **Show who is watching** off nothing is counted either. See [Biggest fans](awards.md#biggest-fans).
- **Achievements arrive backdated.** **Give achievements** is on by default, and achievements are
  worked out from the hours, medals and thumbs up VillaNET already has, so at the first refresh
  everybody holds every step their history reaches: they show in profiles and on the Trophies card
  at once. Nobody is shown a burst of "New achievement" notes for them. Hours on the 24/7 channels
  named in **24/7 channel achievements** (out of the box, `villanet-watts = Alan Watts = 1, 10, 50,
  100, 250`) were never recorded before, so those start from zero. See [Achievements](awards.md#achievements).
- **The soundboard is off, and needs a look at Mumble before it goes on.** Switched on, it is the
  first time VillaNET's Mumble account sends audio. Before you tick **Let people play sounds into
  Mumble**, check what [Setting the soundboard up](voice.md#setting-the-soundboard-up) lists: that account
  must not log in as SuperUser, needs Speak where it sits and Whisper in your voice channels, and the
  server's bandwidth limit must allow 64 kbit/s. **Sounds on the server**, in the new **Soundboard**
  section, says whether it can play.
- **Two changes to the headphones, whatever is switched on.** The headphones now turn slate for
  somebody Mumble does not let speak in their channel, as well as for somebody muted or deafened. And
  only a Mumble name made of plain letters, digits, dots, dashes and underscores is matched to a
  username: a lookalike such as `alİce`, with a Turkish dotted I, used to match the username `alice`
  and now matches nobody, so it no longer shows headphones beside that account's name. Mattermost
  usernames are only those characters, so nobody's real match is lost; **Names that differ** still
  matches any name, compared exactly apart from the case of plain letters. See [Headphones for whoever
  is on Mumble](awards.md#headphones-for-whoever-is-on-mumble).
- **The System Console has a Soundboard section**, after Mumble, and **Airtime** is now **Airtime and
  awards**, with the new settings in it. A settings backup carries the new settings; who chose what,
  who opted out (until 3.2.1), the new hours and the sounds stay in the plugin's store and are named
  in the file's `notIncluded` list.
- **Two answers say more.** `POST /api/v1/schedule` answers the new plan's id beside `ok`, so the plan
  sheet can offer to share it, and `GET /api/v1/clips/cards` answers each card's thumbs up, whether
  the reader gave one and whether they may, so it is now per reader and never cached. Nothing in the
  panel needs anything from you for either.
- Upgrading from 3.0.0 or earlier? Read [Upgrading to 3.1.0](#upgrading-to-310) first: everything
  in it still applies.

## New in 3.2.0

- [Awards by your name](awards.md#awards-by-your-name): up to four of your awards, in your order, beside your
  name in posts, on your Live now card and beside "Clipped by", chosen in the Trophies card's **You**
  tab; or **Automatic**. A past month's medal can be chosen too, with a star where its place was.
- [Biggest fans](awards.md#biggest-fans): each linked streamer's biggest fan, in the streamer's and the fan's
  profiles, in a **Biggest fans** list on the Snoopers tab, as a quiet line on the streamer's Live now
  card, and as a gold heart the fan may choose to show. Not being counted was a switch in the You
  tab, and a line in your own profile popover, linked or not, until 3.2.1 took it away.
- [Achievements](awards.md#achievements): five families of coins, in profiles, on a new **Achievements** tab
  of the Trophies card, and in the You tab with how far you are to the next step; a quiet "New
  achievement" note in your own panel when you reach one.
- [Sharing a plan](up-next.md#sharing-a-plan): a plan posted into a channel as a card, from Up next or straight
  after saving one, with **Join** and **Watch** on it.
- [Soundboard](voice.md#soundboard), off by default: short sounds people in Mumble play into their own
  channel from the panel's footer bar, added from a sound file, the microphone or a VillaNET clip,
  with **Sounds on the server** in the System Console.
- [@names in stream titles](unlocking.md#names-in-stream-titles): `@dave` in a title opens Dave's profile card,
  where a hashtag opens a search.
- The thumbs up on a shared clip's card; see [Sharing a clip](panel.md#sharing-a-clip).
- The Trophies card's row of tabs scrolls on a narrow window, rather than cutting the last tab off.
- Your own profile popover offers your takebacks: deleting your sounds, and, until 3.2.1, not being
  named as a biggest fan. They work whether or not you are linked.
- The two headphone changes above.

## Upgrading to 3.1.0

- **Nothing about Twitch happens until an admin switches it on.** Both of its switches, **Show people
  live on Twitch** and **Play Twitch streams inside VillaNET**, are off by default. Until then the
  server asks Twitch for nothing, no browser is sent to Twitch, and nobody can connect. To use it,
  follow [Setting it up](up-next.md#setting-it-up) under Twitch: the one new step is adding VillaNET's OAuth
  Redirect URL to the Twitch application IGDB already uses.
- **The lock screen is much simpler.** It is the panel's emblem, dimmed, with a padlock on it, and
  the black bar for the token at the foot, where the panel's own bar sits, with one line over it that
  says something only when there is something to say. A line under the emblem says why the lock is up,
  when there is a reason. It no longer tells anybody that they can be let in, or whom to ask, and a
  system admin sees nothing extra on it: no way to let themselves in, no alerts, no set-up words. Those
  are in the System Console, and the alerts show in the panel once it is unlocked. **Who to ask** is
  gone from **Access**: a value saved for it is ignored, and a settings backup that has it restores as
  usual, listing it as a setting this version does not have. See [The lock screen](unlocking.md#the-lock-screen).
- **The airtime boards and medals rank people, not stream keys**, whether or not Twitch is on, so
  that somebody's Broadcast Box and Twitch time can share one row. On a server where each linked
  stream belongs to a different person this changes nothing you can see, except that two people on
  exactly the same seconds are now ordered by their names.
- **A chat bridge fix.** With **Bridge Mumble chat into a channel** on, every earlier release let
  anybody who could connect to the voice server ring every phone on the team, which the bridge's
  filter is there to stop. `@aLL` and `@all_` went through, because only three spellings
  of each word were defused; so did `@al&#108;`, because Mattermost decodes a character reference
  before it looks for mentions; and so did any message from somebody who called themselves `@all` in
  Mumble, because their name was not defused at all. From 3.1.0 none of them mentions anybody: see
  [What is filtered, and why](voice.md#what-is-filtered-and-why). There is nothing to do.
- **Title searches come only from the panel.** `GET /api/v1/media/search` now answers 403 "Search
  from the panel." to a request that does not carry `X-Requested-With: XMLHttpRequest`, which the
  panel always sends and an image in a post cannot. Before, a Markdown image pointing at it made every
  linked reader's browser search TMDB, Steam or IGDB in their name. For the same reason, being linked
  no longer lets somebody have the server fetch a picture for any title they name, only for the titles
  the panel shows them (see [Security posture](security.md#security-posture)). The panel asks for nothing else,
  so nothing in it changes; a script of your own that calls the search must send the header.
- **A save no longer takes a stream down early.** **Missed checks before a badge comes off** now
  counts only the poller's own checks, one each **Poll interval**. Before, a plan, What's on?, link
  or settings save made a poll of its own that counted as a check too, so a stream that dropped for a
  few seconds while somebody saved something could lose its badge, have its What's on? taken down and
  its Clips recording stopped. The same goes for the three failed reads after which the panel is
  emptied. There is nothing to do.
- Upgrading from 2.11.0 or earlier? Read [Upgrading to 3.0.0](#upgrading-to-300) first: everything
  in it still applies.

## New in 3.1.0

- [Twitch (optional)](up-next.md#twitch-optional): people who have unlocked VillaNET can connect their Twitch
  account. While they are live on Twitch they wear the live badge, have a Live now card with their
  Twitch title, category, viewers and picture, and their Twitch time counts on the airtime boards and
  medals, merged with their Broadcast Box time and never counted twice. With **Play Twitch streams
  inside VillaNET** also on, the stream plays in the panel in Twitch's own player. Somebody live on
  both gets one card, the Broadcast Box one, with **Also on Twitch ↗**.
- **Twitch connections** in the System Console: the OAuth Redirect URL to register, who has
  connected, Disconnect, block, 24/7, and **Delete all Twitch data**, all of it working whether or not
  the switch is on.
- Disconnecting Twitch is open to everybody who has connected it, from the lock screen too.
- A much simpler lock screen, the same for everybody; see [The lock screen](unlocking.md#the-lock-screen).
- The Clips row under the player is gone: the clapper opens Clips.
- The chat bridge fix and the title search fix above. Also: a stream key in Broadcast Box's reason
  for refusing somebody's playback is taken out before the reason is logged, as the Clips recorder's
  already was (see [Security posture](security.md#security-posture)); and the hashtag search forgets the people
  and channels it looked up when its reader signs out (see
  [Hashtags in stream titles](unlocking.md#hashtags-in-stream-titles)).

## Upgrading to 3.0.0

- **Upgrade Mattermost to 11.11 first.** 3.0.0 supports only the latest Mattermost, 11.11.0 and
  later; 2.11.0 ran on 9.0 and later. On an older server 3.0.0 will not start: Mattermost stops it
  with "plugin requires Mattermost 11.11.0". Until the server is upgraded, 2.11.0 is the release for
  it.
- **The panel is locked for everybody who has not linked a stream**, system admins included, from
  the moment 3.0.0 is enabled. Streamers who linked their stream with an earlier release are already
  unlocked and need do nothing. Everybody else sees the lock screen the next time they open VillaNET,
  and people with no bearer token can only watch once an admin lets them in. So straight after
  enabling, go to **System Console → Plugins → VillaNET → Access** and let in the people who should
  watch. See [Unlocking Matty](unlocking.md#unlocking-matty).
- **Clips is on as soon as 3.0.0 is.** The server starts recording every live stream that is not a
  24/7 channel at its first poll, keeping the last two minutes of each on its own disk — see
  [What the server records](panel.md#what-the-server-records). If you would rather decide first, switch
  **Let people clip streams** off under **Clips** straight after enabling the plugin: that stops
  every recording at once and wipes what was held.
- **Check two things on the Mattermost host before relying on it**: that it can exchange UDP with
  Broadcast Box, and that Mattermost's file storage is the local disk. See
  [When clipping does not work](panel.md#when-clipping-does-not-work).
- **A stream-key fix.** Every release before 3.0.0 passed Broadcast Box's answer to a playback request
  on to the viewer's browser as it was, and Broadcast Box v2.0.2 names the stream in that answer after
  its stream key (`a=msid`, and the `cname`, `msid` and `mslabel` of each `a=ssrc`). So anybody who
  watched a stream in VillaNET could have read its key out of their browser's developer tools, and a
  server log written with **Log WHEP negotiation** on holds the keys too. From 3.0.0 the plugin puts
  `villanet` in their place before anything sees the answer. What a known key gives anybody depends on
  Broadcast Box, not on the plugin: with every key reserved, `STREAM_PROFILE_POLICY=RESERVED` and port
  8080 open only to the Mattermost server and the proxy, as [LOCKDOWN.md](../LOCKDOWN.md) describes,
  nothing; with an unreserved key under the default policy, publishing to it. Changing a key makes it
  a new stream as far as VillaNET is concerned — its airtime stays filed under the old one and its
  streamer links again — so the fix to reach for is Broadcast Box's (see [Locking publishing
  down](unlocking.md#locking-publishing-down)). Delete old server logs written with **Log WHEP
  negotiation** on.
- **A second stream-key fix: the Pop out address.** With **Public watch URL** set, every earlier
  release put each live stream's watch address into the stream list that every signed-in browser is
  sent. That address is the public page followed by the stream key, so every key was in every browser,
  watching or not. From 3.0.0 the list carries no address. Pop out is a link through the plugin,
  offered only to people who have linked a stream, and it redirects to the watch page. See
  [Why the pop-out link defaults to off](unlocking.md#why-the-pop-out-link-defaults-to-off). If that setting was
  ever filled in, treat every key as known, as above.

## New in 3.0.0

- [Clips](panel.md#clips): clipping, the Clips list, upvotes, **Best Clipper**, sharing a clip into a
  channel as a card, and each clip carrying its stream's game, movie or show.
- The **Top Snooper**'s gold binoculars, for whoever is first on the all-time Snoopers board; see
  [The Top Snooper](awards.md#the-top-snooper).
- Games that are not on Steam, from IGDB through a Twitch developer application, and the titles and
  their cover art remembered across restarts; see [Movies and games](up-next.md#movies-and-games-optional).
- The [birthday list](voice.md#birthdays) in the System Console folds when it has more than four people.
- The header's wordmark is the VillaNET emblem and **VILLA**, with **NET** in red; see
  [Changing the artwork](panel.md#changing-the-artwork).
- **Banner placement**: the banner at the top only, or the top and the bottom; see [Banners](panel.md#banners).
- A tidier **System Console** page: sections in the order an admin sets things up, shorter help, and
  one look for the plugin's own controls; see [Settings](install.md#settings).
- The stream-key fix above.
- **The lock screen.** VillaNET is locked until somebody unlocks it with their bearer token, or a
  system admin lets them in to watch, in the new **Access** section, which can also unlink anybody's
  stream. A bearer token pasted into a message by mistake is refused before it is posted. See
  [Unlocking Matty](unlocking.md#unlocking-matty).
- **A tidier panel.** Clips open from the clapper in the header. The footer is one quiet bar
  whose small tools open sheets, one at a time. Upvotes are a thumbs up. Up next shows only while
  something is planned. See [The footer bar](panel.md#the-footer-bar).
- The Pop out fix above.

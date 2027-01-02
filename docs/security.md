[The Matty Plugin manual](README.md)

# Security and limitations

## Security posture

The plugin was reviewed across five surfaces — HTTP API, the WHEP relay, secret handling,
concurrency, and the webapp — with every finding checked against the code before being acted on.
What that produced, beyond the fixes themselves:

- **The panel is locked, and the lock is the server's.** Every route has a class (open, watch,
  watch-or-admin, member, linked) checked by one gate in front of all of them, before any meter is spent or
  anything the request carries is read; a route nobody has classified is linked-only, and a test fails
  if a route in `api.go` has no class or anything is dispatched above the gate without its own check.
  "Linked" means both of a link's entries agree, whether the question is what somebody may do or
  whose stream it is. While the store cannot be read, what somebody may do is answered 503, never as
  locked or unlocked, and a stream's card and its row on a board name nobody. "Member" is linked
  people and, while [Let everybody in](unlocking.md#let-everybody-in) is on, members too: any account
  that is not a guest or a bot. A member may then also upvote clips, join plans, and see and choose their own
  awards; somebody on the let-in list alone never may. The let-in list is written only by
  compare-and-set and fails closed.
  The panel's lock screen is a courtesy on top. See
  [What the server holds to, and where it stops](unlocking.md#what-the-server-holds-to-and-where-it-stops).
- **Two kinds of address a user supplies reach an outbound request: a phone's push address and, with
  Keep copies of pictures from other sites on, the address of a picture somebody posts. Each only
  under rules of its own** (for the second, [Pictures from other sites](#pictures-from-other-sites)).
  Every other outbound URL is the admin's or fixed in the code. The ones
  to Broadcast Box are built from the admin's `BroadcastBoxURL`; a stream key only ever becomes a
  bearer token, and the HTTP client refuses redirects so that token cannot follow one somewhere
  else. Twitch's addresses are fixed in the code. Twitch ids and logins come from Twitch's own
  answers and are checked against a strict pattern before they are used or kept, a preview picture
  is fetched only from Twitch's picture host at a path Twitch's own answer gave, and the callback's
  one-time code goes only to `id.twitch.tv`. With **Send push notifications to Matty** on (off by
  default), anybody signed in may register a push address for their own Mattermost session, and the
  server then posts to it ([Push notifications](push.md)). That address is confined:
  - **When it is registered** it must be at most 1000 bytes of printable ASCII, an absolute
    `https://` address with a host and no user name or fragment (`http://` only to a push server the
    admin listed, and with **Only the push servers listed above** nowhere else at all), not at
    `localhost`, a name under `.localhost` or an address written out that the dialer below refuses
    (unless its push server is listed), with keys that are a valid P-256 point and a 16-byte secret,
    and this server's current push key.
  - **At every connection**, the push client's dialer checks the address it is about to connect to,
    after the name has been looked up, so no answer from a name server can lead it elsewhere: a push
    server the admin did not list must be at an address that is globally reachable by IANA's IPv4
    and IPv6 special-purpose registries (loopback, private, shared, link-local, documentation,
    benchmarking, translation, 6to4, Teredo and the rest refused, an IPv4-mapped address as the
    IPv4 address it maps), and at port 443 where this server itself is reached: the networks this
    machine is on, and where the names of this server and what stands beside it lead, as for
    [pictures from other sites](#pictures-from-other-sites). That is checked here and not at
    registration, and a name that cannot be looked up stops no push: where it led in the last day
    counts meanwhile, as far as this server has seen since the plugin started or one of the names was
    changed. A listed one is still never reached at a link-local, unspecified,
    multicast or broadcast address (link-local through NAT64 included), `0.0.0.0/8`, or a cloud's
    metadata or platform service (`fd00:ec2::254`, `100.100.100.200`, `168.63.129.16`, and the last two
    through NAT64), nor
    on this machine unless its line names it. Only the well-known NAT64 prefixes (`64:ff9b::/96`,
    `64:ff9b:1::/48`) are known to be translation: on an IPv6-only network whose NAT64 uses a prefix
    of its own, an address under that prefix looks globally reachable and leads to whatever IPv4
    address it embeds, your LAN's included, so there the firewall in front of the Mattermost server
    must refuse that prefix. Port 443 at your own public address and at machines of yours with a public
    IPv6 address is reached like any push server's, since a push server of your own is often there, and
    a public address of yours that none of the names lead to as seen from this server counts as
    anybody's; a firewall rule or **Only the push servers listed above** keeps the push client from them.
  - **The client** uses no proxy from the environment (a proxy would connect for it), follows no
    redirect, gives up after 5 seconds to connect, 5 for TLS and 10 in all, takes at most 16 KiB of
    headers and no answer below `200` (one that switches protocols is refused and its connection
    closed), gives an answer's body at most a second once its status has come and reads at most 4
    KiB of it, throwing it away, and has at most 4 requests open to a push server and 8 in all.
    Within these limits an account can still delay other people's pushes, by seconds and, with many
    such accounts, by tens of seconds, by pointing its phones at push servers of its own that answer
    slowly; **Only the push servers listed above** prevents that.
  - **What goes there is not the requester's to choose**: one encrypted message of at most 4 KB, to
    the keys they gave. Before anything else is sent to a new address, it gets one check message,
    whose random number the phone's Matty must send back from the same session; so pushes reach
    only an address the person's own phone reads. New registrations are held to 6 in 10 minutes a
    person.
  - **The address is a capability** (anybody who has it can send to that phone, and with the
    phone's secret, send pushes it shows), so neither is ever logged, part of a key's name, in a
    refusal or on the System Console's card, and an error from the client never carries them: logs name the push server's host, the status and
    a fixed word for what went wrong.
- **Talking from Matty is the server's, and passes voice on without keeping it.** Off unless an
  admin switches it on. Joining, moving and muting are for people who are linked or let in, and are
  refused to everybody else at the gate; leaving is a takeback, open to anybody. Every voice route is
  answered only to a request carrying `X-Requested-With: XMLHttpRequest`, so a picture or a link in
  a post can do nothing with it; joins are held to 6 a minute a person and 50 people at once. A
  session ends when the person's access goes, and when the Mattermost session they joined from
  signs out, each looked at once a minute. The phone's voice reaches the server over DTLS-SRTP, on
  the one UDP port (or, with **Also take voice over TCP** on, the TCP port of the same number, where
  the server takes the phone's connection, never opens one of its own, and holds only so many: of
  those that no phone has claimed, and of each phone's), and goes on to Mumble over TLS; the server
  reads only each packet's audio level and the first bytes that say how long it plays, and never
  decodes, records or keeps the sound. A person's voice goes up only while they are talking by that
  level, and never while they, or a Mumble admin, have muted them. The name a person has on the
  Mumble server is chosen by the server from their Mattermost username, never by the phone, and is
  never the plugin's own connection's name, one of the names left out, or another phone session's on
  this server. See
  [Talking from Matty](voice.md#talking-from-matty).
- **What the Mumble server sends can cost the connection to it, and never the plugin.** A message
  that makes no sense is left out. One that goes wrong while it is handled ends that connection with
  nothing left waiting on it, the admins' card says that it stopped, and the plugin dials again
  after its ordinary wait: five seconds at first, and up to five minutes for a server that does so
  each time. What is kept of the server's channels and people is bounded (32 MB; channels more than
  100 deep are not shown), and a server that stops reading has twenty seconds before its connection is let go.
  A name is passed on up to 200 characters, and so is a reason the server gives somebody; why the plugin
  could not connect is logged and told the admins up to 1000. The
  Mumble library is a patched copy, since nobody maintains it any more (`third_party/gumble`).
- **What the server contacts besides Broadcast Box**, each only when an admin has switched it on, but
  for GIPHY, which is on until an admin switches it off:
  the Mumble server, TMDB, the Steam store and IGDB, Twitch, Steam, Hytale, the UnifiedPush push
  servers people's phones name, the ntfy server an admin enters (also for a test they send before
  switching it on), GIPHY and GitHub. That is the Mumble server for voice, talking from Matty
  and the chat bridge; TMDB, the Steam store and IGDB for title lookups; Twitch (`id.twitch.tv`,
  `api.twitch.tv` and `static-cdn.jtvnw.net`) for Twitch live; Steam (`steamcommunity.com` and
  `api.steampowered.com`) for Steam status; Hytale (`connect.accounts.hytale.com`) for Hytale names;
  the UnifiedPush push servers for push notifications; the ntfy server for
  [the admins' notices](ntfy.md#what-is-sent-where); GIPHY (`api.giphy.com` and its picture servers)
  for [the GIF picker](#the-gif-picker), while Mattermost has one and somebody uses it; and GitHub for **Look for updates** and for
  **Minimum Matty version** set to the latest release (`api.github.com` for each look, and, for
  **Look for updates**, `github.com` and GitHub's file hosts under `githubusercontent.com` only when
  a system admin presses Install). `LOCKDOWN.md` lists them host by host, and gives the push
  notifications' outbound rule.
- **A push is sent only when Mattermost decides to push**, from its push hook, which the plugin
  answers at once without reading its store or the network, and never by changing or cancelling
  Mattermost's own push. It carries what Mattermost's own push carries under its push notification
  contents setting, and nothing else; each is encrypted end to end to the phone (RFC 8291), signed
  with this server's own push key (VAPID, RFC 8292), a key that never encrypts anything and is never
  shown, logged, backed up or sent. Before each push the phone's Mattermost session is read: one
  that has expired or is somebody else's drops the registration at once, and one that cannot be
  read is sent nothing, is read again about a minute later, and drops the registration if it still
  cannot be while other sessions can be; while Mattermost can read no session, nobody is taken as
  signed out.
- **Connecting Twitch cannot be started by a link, an image in a post or another site:** the window
  needs a single-use ticket that only the panel can get, through a CSRF-protected request. It cannot
  be used to attach someone else's account either. The state is single-use, ten minutes,
  server-side, and bound to the user who started it; the return must carry that same user's
  interactive session (a bot, a personal access token or an OAuth app cannot connect); and Twitch's
  ID token must carry the nonce issued with that state, so a code that leaks cannot be redeemed by
  anyone else. No Twitch token outlives the request that received it. From 4.11.0 a sign-in can also
  be started by Matty, in a window of its own: it can only be finished by the same session through
  the app's own route, never by a browser, and one started in the panel can never be finished there.
  From 4.16.0 Matty Plasma does the same with the person's own browser in place of that window. The
  browser then connects nothing: its page hands the answer to the Matty on that computer, which drops
  it unless it started that very sign-in at this very server, and this server takes it from no other
  session. So a sign-in address that somebody posts connects nobody's account to theirs. A browser
  that says it is on a phone or a tablet, where Matty Plasma does not run, is handed nothing, and the
  sign-in is spent there. Where an answer is handed over, another program on that device and other
  accounts on the same computer can read it, so nobody should approve a sign-in they did not begin.
  Only people who have unlocked the panel with their bearer token can connect, checked again when
  Twitch sends them back, and a Twitch connection unlocks nothing.
- **Connecting Steam or Hytale cannot be started by a link, an image in a post or another site, and
  cannot attach somebody else's account**: the same single-use ticket, ten-minute state and
  own-session check as Connect Twitch. Steam's signature covers the state, its sign-in is checked
  field by field against Steam's own fixed address before Steam is asked to confirm it, and each
  sign-in is accepted once. Hytale's code is bound to the state by PKCE, whose verifier never leaves
  the server, and the profile is read once and the token revoked at once. A sign-in started by Matty
  can only be finished by the same session through the app's own route, never by a browser. Only
  people who have unlocked the panel can connect, checked again on the way back.
- **The Steam Web API key and Hytale's client secret go only to Steam's and Hytale's own servers**,
  in headers, never in an address, and are never logged or sent to a browser or an app. Nor is a
  Steam or Hytale sign-in, a code, a token, a ticket or state, or anybody's Steam ID, Hytale profile
  id or username logged.
- **Steam status, Hytale names and the Twitch channels people connected reach only people who can
  open the panel**: they are served by their own route behind the access gate, never in the stream
  list, which every signed-in browser receives. That list names somebody's Twitch channel only while
  they are live there. Nobody's Steam status is shown in the System Console, which works for a locked admin.
  The [achievements](awards.md#connecting-steam-twitch-or-hytale) for connecting one (4.18.0) keep to that:
  they say that an account is connected and never which, and the boards, which every signed-in browser may
  read, are sent to a locked reader without them. The word that tells every browser to read the boards again
  is made with a secret of the server's, so nobody can use it to check a guess at who has connected one. The
  panel and both apps let go of the boards they hold the moment somebody is locked or signs out. Everybody
  sees one only where its owner chose to show it beside their own name.
- **Twitch's player, when an admin allows it, runs in a frame with Twitch's own permissions:** it can
  play sound, autoplay, go fullscreen, show browser dialogs, and open windows that are not sandboxed
  (in the desktop app, including the app's built-in window for plugin pages, which carries the
  Mattermost session). It cannot navigate or read the Mattermost page, and nothing acts on messages
  it posts. It is sent only this server's origin as a referrer. Twitch sees this server's address and
  the viewer's IP address and, if the viewer is signed in to Twitch in that browser (in the desktop
  app, connecting Twitch signs it in), who they are.
- **On a phone, Twitch's player runs on a page of this server that holds nothing else**, and only
  while that switch is on and somebody taps a Twitch stream in Matty 0.1.36 or newer: `GET
  /api/v1/twitch/player?t=`, which needs no Mattermost session, since a phone's player has none. Its
  ticket is the right to it: asked for by somebody signed in, for one Twitch channel this server
  follows, signed with the plugin's own secret, good for two minutes on any node, and checked again
  with the switch, the Site URL and the channel when the page loads. The page is an `iframe` of
  `player.twitch.tv`, allowed autoplay but not full screen, and one short script of its own that
  fits the page to the screen: nothing drawn over it, a policy that lets it run only that script,
  frame only Twitch's player and be framed by nothing, no caching, and only this server's origin as
  a referrer, so Twitch never sees the ticket. No Mattermost token or cookie is in the phone's
  player. What Twitch sees is what it sees in a browser.
- **No Twitch secret is logged or sent to a browser**: not the client secret, the application's
  token, a person's one-time code, token or ID token, nor the ticket, state or nonce of a
  connection. A Twitch stream in the stream list carries no stream key, and its handle is a separate
  HMAC that can never be a Broadcast Box stream's, so it can never reach the WHEP relay, the preview
  stills or the Clips recorder.
- **What the server tells those services about itself is the product's name, never the server's.**
  The title lookups introduce themselves as `MattyPlugin/<version> (Mattermost plugin;
  +https://github.com/vvilla-01/matty-plugin)`; push servers are told `MattyPlugin` alone, and the
  **Contact for push servers** when an admin sets one; the name a server has given the plugin is only
  ever shown to people on that server.
- **Title lookups, when an admin switches them on, stay on the server.** Somebody's search text
  goes to TMDB or Steam as a query parameter, or to IGDB in the body of the query, and nothing else
  of theirs does. What goes to IGDB is reduced first to letters, digits, spaces and a few marks, so
  nothing typed can end its search or start another clause. Pictures are fetched
  only from addresses the providers' own answers gave, over https, from a fixed list of image
  hosts, never following a redirect off that list, capped in size and checked to be a picture —
  then relayed, so no browser ever contacts any of them. A title is asked for by an id the
  server checks against a strict pattern, and its details are looked up again by the server rather
  than taken from the browser. Adult titles are refused however they are asked for. The server
  keeps to its own budget with each provider (Steam 30, TMDB 120 and IGDB 120 calls a minute, IGDB
  at most 4 a second and 4 at once), shares one fetch
  among everybody asking for the same thing at once, and treats a provider's "slow down" as
  temporary rather than remembering the title as missing. The TMDB token is never logged, never
  sent to a browser, and — like every plugin setting — kept by Mattermost in its configuration as
  plain text. The Twitch client secret and the access token it earns are never logged, never sent
  to a browser, and the token is never written to the database; the secret, like every plugin
  setting, is kept by Mattermost in its configuration as plain text. Remembered searches are filed
  under a hash rather than the words, so they do not appear in Mattermost's logs; they are not tied
  to who searched.
- **The hashtag search has no powers of its own.** It is sent by the reader's browser, as the
  reader, to Mattermost's own search API, so it finds only what that person could find in
  Mattermost's search box; the plugin's server is not involved. Messages are shown as text, never
  as HTML, and "Open in Mattermost search" only ever puts a single hashtag into the search box. The
  people and channels it looks up are forgotten when its reader signs out, and a search still on its
  way then cannot put them back, so the next person on the same page never sees full names
  Mattermost sent only to an admin.
- **No stream key is serialized to a browser**, but for a person's own, and for the lists only a system admin gets
  (see "no key reaches a browser" below). Streams are addressed by an HMAC handle. There is a
  test asserting the marshalled snapshot contains no key, including for an unnamed stream, whose
  title used to be the key itself. Nor is one in the answer to a playback request any more:
  Broadcast Box v2.0.2 names each session's media stream after its key, every release before 3.0.0
  passed that on to the browser, and the plugin now writes `stream` in its place before anything —
  the browser, or the log with **Log WHEP negotiation** on — sees the answer. See
  [Upgrading to 3.0.0](upgrading.md#upgrading-to-300). Nor is one in the stream list any more when **Public watch
  URL** is set: Pop out is a redirect, for linked people only, and a test checks the list carries no
  `watchUrl`. The panel is not told the Broadcast Box URL either; until 3.0.0 `/me` carried it, though
  nothing used it.
- **Client-facing errors are fixed strings.** Transport errors wrap `*url.Error` and carry the
  origin's LAN address; upstream bodies can carry anything. Detail goes to the server log only,
  and not a stream key with it: Broadcast Box's reason for refusing a playback request is logged
  with the key taken out, in any case, before the reason is cut to 200 bytes, so a key across the
  cut leaves no half behind. That holds for the panel's playback relay as for the Clips recorder;
  until 3.1.0 only the recorder's was cleaned, after the cut. The exception is configuration
  validation, which is deliberately specific so an admin can act on it, and contains no secrets.
- **Writing to the schedule is for linked streamers, checked on the server.** Planning a stream,
  changing one and joining one each need the caller's stream linked, except that while
  [Let everybody in](unlocking.md#let-everybody-in) is on a member may also join one. They are
  refused with a 403 otherwise (planning and changing at the gate, joining in its handler, which also
  says `locked` or `watch_only`), before a title is looked up, so nobody who cannot plan can make the server call TMDB,
  Steam or IGDB through it. Taking something back — cancelling your own plan, leaving one — never needs
  it, and an admin's cancel is unchanged. A link that cannot be read is answered as the store
  failing, not as "link your stream first". Reading the schedule is open to every signed-in user.
  **What’s on?** follows the same rule: setting it is for linked streamers, refused before anything
  is looked up, and taking it down never needs the link. A picture the server does not already hold
  is fetched only for a title the panel can be showing anybody — a plan, What's on? on a live card, a
  search's results — or, for somebody linked, two more: a clip's tag, or their own What's on? before
  it has aired. Anything else is answered 404 with no provider asked, so nobody can
  walk the providers' ids through it. Being linked is not a pass for any title, as it was until
  3.1.0: a Markdown image in a post is fetched by every reader's browser with their own session, and
  Mattermost checks no CSRF token on a GET (its image proxy, which would fetch it without the
  session, is off by default), so anybody who could post — somebody locked, a guest, somebody in
  Mumble through the chat bridge — could have had every linked reader do the walking for them. A
  title search is a `POST`, with what to look for in its body: nothing that merely loads an address
  can make one, in a browser or in any other client, and Mattermost checks the CSRF token of a
  `POST` made with a cookie session. (Until 3.5.0 it was a `GET` answered only with the
  `X-Requested-With` header a browser's image cannot send, which is a fact about browsers and held
  for nothing else.) The caller's own stream profile, which is read from Broadcast Box on every
  call, is still a `GET`, answered only with that header.
- **Clips follow the lock, checked on the server.** Every route under `/api/v1/clips` asks first, before
  it reads anything the request carries. Looking (the list, a clip, the cards, a clip's video and its
  picture) is for linked people and people let in. Upvotes are for linked people and, while
  [Let everybody in](unlocking.md#let-everybody-in) is on, members, for whom `canVote` is true.
  Everything else (reports, shares, drafts, deleting, and the streamer's switch and wipe) is for
  linked people. A let-in caller on a route that is not theirs gets 403 `watch_only`, and every
  `can…` flag for what they may not do is false in what they can see. So somebody
  locked gets the same 403 `locked` for a clip that exists, one that has gone, one that never did and
  an id that is not one, its own clipper included, and spends nothing metered. A yes is reused for ten
  seconds by the routes a playback or a channel of cards would otherwise ask dozens of times (a video,
  a picture, a draft's video, the cards); a no is remembered for two seconds, so a refused caller
  cannot make the store work for every request, and a failure never is; a link that cannot be read is
  answered as the store failing. System admins are asked like everybody else there. The System
  Console's `/api/v1/admin/clips` routes are the one exception: `manage_system`, and no link, so every
  admin can moderate.
- **History cleanup reads Mattermost's database and deletes messages, only once an admin has
  confirmed it.** It is off by default and works only on PostgreSQL. It reads Posts, Channels, Teams
  and FileInfo through Mattermost's own connection to the database (the plugin driver), on the main
  database server, with single SELECT statements and every value passed as a parameter, and writes
  nothing with SQL. Each night it deletes old messages only through the plugin API's `DeletePost`. A
  file is removed only when no kept message uses it, only under the Local storage directory
  (`FileSettings.Directory`), and only when it is a regular file, never a link or a folder. See
  [History cleanup](history.md).
- **Two parts of the plugin write to Mattermost's tables with SQL**, because the plugin API cannot remove
  anything for good: Database cleanup, and the end of a [stream's chat](panel.md#chatting-with-a-stream). Both
  only delete, and only on PostgreSQL. The second is on from the start, until an admin switches **Chat with
  streams** off and the last chat has ended. It removes one channel at a time with what is in it, and only
  one that the plugin wrote down as its own before it made it. Each statement asks for that channel's id, its
  random name, who made it and that it is archived, and removes nothing when one of them is different. While
  [Delete 24/7 stream chat messages after 24 hours](panel.md#the-chat-of-a-247-channel) is on, which it isn't
  from the start, single messages also go from a 24/7 channel's chat, which stays and so isn't archived: only
  ones that are marked deleted and were sent more than 24 hours ago, by the same id, random name and maker.
- **Deleted messages are removed from Mattermost's database only while an admin has that switched on.**
  Database cleanup is off by default. It removes only messages
  already marked deleted, for some days at least, and never a pinned one. Each batch is a single statement
  that locks its messages, holds them to those rules again and deletes them, whole or not at all, and leaves
  nothing open on Mattermost's connection when the plugin ends in the middle of one. The only values in it
  are numbers and quoted ids that the database gave, nothing that people wrote. Nothing goes on the first
  day. Files go under the same limits as History cleanup's. Its card and its notices name no message. See
  [Database cleanup](database-cleanup.md).
- **Inactive accounts are touched only while an admin has that switched on.** It is off by default
  and works only on PostgreSQL. It reads when accounts were last used from Users, Bots, Status, Sessions,
  UserAccessTokens, ChannelMembers and Posts, in the same way: SELECT only, on the main database server,
  every value a parameter, never a token, and of a password only whether there is one. It erases an account's
  password, which signs it out everywhere, and later deactivates it, both only through the plugin API. Its owner
  is told some days before each in a direct message. It holds no link, and asks for nothing but opening the
  chat or, once the password has been reset, choosing a new one with "Forgot your password?" on the sign-in
  page. System admins' own accounts are left alone, and they are told what was done to whom. See
  [Inactive accounts](inactive.md).
- **Notices go only to the ntfy server an admin enters**, and only while they have that switched on, apart from
  a test they send with what is on the settings page. It is off by default. The plugin's own hold no person's name and nothing anybody wrote; announcements marked for
  it, and what an admin writes there, go as they are, and whoever runs the ntfy server or may read the topic
  can read them. The access token goes to that server alone, with no redirect followed, and is never logged
  or shown, also when an answer repeats it. A file it is read from has to have `ntfy` in its own name or its
  folder's, is read on the server only, and what is wrong with it is said without a word of what is in it. The
  token in `/etc/ntfy/credentials.conf` is used where that file is there and the setting was left as it is. See
  [Notices to ntfy](ntfy.md#what-is-sent-where).
- **The bot posts only where an admin says.** With announcements on (off by default), the plugin's bot posts
  the ones system admins make in the channels they pick, and the one the list starts with, an advertisement
  for the Matty apps in the oldest team's Town Square, until an admin changes, pauses or deletes it. Its
  pictures come with the plugin. The uploaded pictures are served at `/static/announce/<id>` with no session,
  to anybody who has the address, so that every Mattermost app can draw them, and cached for a year. See
  [Announcements](announcements.md). With levels on (off by default), the bot says when somebody reaches a
  level, as an admin chooses: in a message only that person sees (the default), posted in the channel and
  thread where they wrote, or posted in one channel the admin names. See [Levels](awards.md#levels).
- **Drafts are their owner's alone**, their video included; anybody else asking for one is told it
  does not exist. Clip files are served only through the plugin's own routes, after that check, as
  `video/mp4` with `nosniff`, a sandboxing `Content-Security-Policy` and `private, no-cache`, with
  Range support so a player can seek. Nothing offers a download.
- **No stream key goes into a clip.** Clips and drafts name their stream by its handle, and by a tag
  that is a second, separate HMAC, kept in the store and never sent anywhere (made with its own
  prefix, since for an ordinary lower-case key the handle's own HMAC would otherwise have been the
  same). Files are named by the clip's id and logs name the handle; a title is cleaned of the
  clipper's bearer token and stream key and of the stream's key, and a tag of the stream's key.
- **The shared snapshot carries no clip content**: how many clips there are, when the newest was
  published and a hash of the list, each live stream's recording state and when its recording began,
  the ends of streams that are held (by the titles already on their cards), and the Best Clipper's
  name and score, which is an award like the medals, with the id of their best clip, which only the
  routes behind the check will look up. Titles, pictures, voters and posts come only from those
  routes.
- **The recorder talks to Broadcast Box and nothing else**: its own WHEP session per recorded stream,
  through the same relay code as a viewer's, then media over UDP with no STUN, TURN or mDNS, taken
  only from the IPv4 addresses of the Broadcast Box URL's host — Broadcast Box's public
  `NAT_1_TO_1_IP` is ignored. It never asks the publisher for a keyframe. The plugin leaves its sessions
  out of every count and face, so it is nobody's watching; Broadcast Box's own pages count it as one
  viewer per recorded stream.
- **Who may clip is checked against a record kept in memory only**: which signed-in person has a
  playback session on which stream — everybody's, linked or let in, whatever **Show who is watching**
  and **Rank the Top Snoopers** say. It is never shown, logged or returned, kept apart from the faces'
  record, at most 4,096 sessions, and each is forgotten fifteen minutes after it was last known to
  be open, and when the plugin stops.
- **Sharing makes posts on people's behalf**, the one place the plugin writes into a channel as
  anybody but its bot: a clip's share and, from 3.2.0, a plan's. A share is posted as the person who
  pressed Share, into the channel they have open, or, while **Share new clips in the main chat** is on, as the person who
  published the clip, into that channel; either way only after the plugin has checked what Mattermost would have checked had they posted it
  themselves, since a plugin's post skips all of it: that they are in the channel and have
  `create_post` there, that it is not archived or shared with another workspace, that a direct
  message's other person is still active, and the team rule for direct messages where it applies.
  Its message is fixed text and a link ("🎬 Matty clip · 0:45", "📅 Matty plan", with the server's
  name for the plugin), never a title or a person's name, so nothing typed can mention, link or
  format there; those ride in the post's props, which the card treats as a hint
  anybody could have forged and which are taken out when the clip is deleted. When a clip goes, the
  plugin edits the props of each of its posts to say so, and a share it could not record is deleted
  again, so that every share stays one it can reach. A plan's post carries even less: its props are
  the plan's id and start time and nothing else, so the card is drawn from the list of plans every
  reader already has, and an edited or cancelled plan leaves nothing of itself in any post; there is
  nothing to track, and nothing to take back.
- **Two hooks look at every post and every edit on the server, while the plugin runs.** First, a
  message that is nothing but a bearer token (a UUID, with or without "Bearer ") is refused: from
  anybody not linked, any such message while the plugin is set up; from somebody linked, their own
  token, also with other words around it; never from a bot, a webhook or Mattermost itself, and an edit only when its words change.
  Nothing about the message is logged. See
  [A token pasted in the wrong place](unlocking.md#a-token-pasted-in-the-wrong-place). Then, a post of
  the plugin's types that it did not itself just make, for that person, channel, kind and id —
  a forgery through the REST API, or Mattermost's own copy when a thread is moved — is posted as an
  ordinary message of another type, `custom_villanet_clip_copy` or `custom_villanet_plan_copy`, with
  every one of the plugin's props blanked, rather than refused, so moving a thread whose root is a shared clip or
  plan still works. An edit to a shared clip's or plan's message is refused ("Shared clip posts can't
  be edited.", "Shared plan posts can't be edited."), and any other edit leaves its props, files and edit time
  as they were, except that its author may hide a link preview; an ordinary post that asks through
  its props to be drawn as a card loses that prop. **Only while it runs**: a `custom_villanet_clip`
  or `custom_villanet_plan` post made through the REST API while the plugin is disabled, crashed or
  being upgraded is not checked, and is drawn as a card once the plugin is back (a forged plan card
  still shows only what the reader's own list of plans says about that id). Its words are the forger's, shown to locked
  readers beside the forger's own name as its author; readers who can watch see only what the server
  says about the clip, which stays behind the check. A card that says its clip has expired is the
  exception: the server has nothing left to say about that clip, so everybody sees the words the
  post carries. (The post types and the props beginning
  `villanet_` keep the names they were given when the plugin was VillaNET, so that posts already
  made go on being drawn and guarded as cards; nobody is shown them.)
- **The soundboard is the server's, not the panel's.** Every route of it has a class: the board,
  adding, renaming, playing and a sound's audio are for linked people; deleting your own, one or all,
  is a takeback, open to anybody. The board, adding and renaming are refused to a linked person whom
  Mumble does not have at that moment. A press is checked against Mumble's live state, never the
  roster the panels were sent: the presser must be found in exactly one Mumble session, by a
  plain-letter name, not muted, deafened or suppressed (and registered, with **Only registered Mumble
  users**), and the plugin's own session must be able to speak; the player reads it all again before the
  first packet and before every one after, so a mute, a move or a departure stops the sound. The
  cooldown, the one-sound-at-a-time gate and the sounds a minute are taken under one lock, so any number of
  tabs or scripts pressing at once get one sound. An upload is strict JSON of at most 80 KB, every
  packet's size and header are checked, every packet is decoded (a decoder that crashes is caught,
  answered as a bad sound and logged, never a stopped plugin), the decoded sound is held to a loudness
  ceiling, the emoji is resolved by the server, and the name is cleaned of the author's bearer token
  and stream key. A sound's audio goes only to its owner and to system admins. Both audio routes, and
  the System Console's list of sounds (which reads every sound's audio to check it), are GETs
  answered only to a request carrying `X-Requested-With: XMLHttpRequest`, checked before any meter
  and before anything is read, so an image in a post pointing at one spends and reads nothing; the
  audio is served with `nosniff`, a sandboxing `Content-Security-Policy` and `private, no-cache`. Who played which sound is told to nobody but the server log. Emoji pictures
  come from Mattermost's own origin.
- **Choices, fans and achievements carry nothing private.** The choices beside names are award names
  only; the biggest fans and achievements are figures already on the boards, or worked out from them. The
  achievements for Matty's official apps (4.14.0) say that somebody has used the app on a phone or on a
  computer, and not which phone or computer, how often or when they last did. Those for a connected Steam,
  Twitch or Hytale account (4.18.0) are not sent to somebody who is locked.
  Every answer that is per reader is sent `no-store`, and what the panel was told in somebody's name
  (their choices, their progress, their soundboard, what their popover may take back, and the cards'
  votes) is forgotten when they sign out.
- **Only the long lists are compressed.** Who is live, the boards, banners, looks, levels, connected
  accounts, the chat of a stream and the clips go out with gzip to a client that takes it. None of them
  has a bearer token, a key or a code in it. An answer that can have one, such as somebody's own
  document (`GET /me`), is sent as it is.
- **Downloading a clip (3.2.1) takes a ticket and never trusts a GET alone.** Downloads are off unless
  an admin switches them on, and only for linked people. Mattermost checks no CSRF token on a GET, so
  the address a browser saves from is no good without a ticket, which only the panel's POST (CSRF
  checked) can get: random, 60 seconds, one person and one clip, one at a time per person, kept only as
  its hash, spent once, 10 per person per 10 minutes, a refusal costing none. The address it is spent
  for is signed with the plugin's own secret for that person and lasts ten minutes, so the desktop app
  and a resuming browser can ask again; every rule (the admin's switch, the link, the clip still kept,
  the streamer's say) is checked again at each step, a refused request writes nothing, and the panel
  opens no address but the plugin's own. The file is served as an attachment with `nosniff`, a
  sandboxing `Content-Security-Policy` and `no-store`, and its name is cleaned of anything a file name
  cannot carry. Each download is logged with the person's and the clip's ids, never the ticket or the
  address.
- **The endpoints that cost something are metered per user**: linking 5 per 15 minutes (a successful
  link proves a token is valid, so it is a guessing oracle), Connect Twitch 5 per 15 minutes,
  profile writes 10 per minute, What's
  on? changes 10 per minute, title searches 40 per minute, title pictures 120 per minute (only when
  not already held), playback 60 per minute. Playback is generous because a grid costs one request
  per tile and Mattermost unmounts the panel when it is closed, so reopening renegotiates every tile
  at once. Clips: drafts 5 per 10 minutes, publishing 10 an hour, upvotes 20 a minute, shares 10 per
  10 minutes, and every other clip write — deleting, a draft's picture, reporting, the streamer's
  switch and wipe, and an admin's actions — 30 a minute; from 3.2.1, download tickets 10 per 10
  minutes. From 3.2.0: award choices 10 a minute, plan shares 10 per 10 minutes, sound presses 30 a minute, 90 from 4.13.0 (and for the
  whole server 8 sounds a minute, or, from 4.13.0, as many as one person could play with the wait an admin has set, when that is more: 60 at a second), sound uploads 20 an hour, renaming and deleting sounds 30 a minute, and a sound's
  audio 60 a minute. From 4.1.0: push registrations 6 per 10 minutes (one the server already holds,
  or one it was sent less than 10 seconds before, costs nothing, and taking one back is never
  metered) and test pushes 3 a minute. From 4.15.0: setting up streaming and having a bearer token shown or
  replaced, 10 per 10 minutes together. None of these is
  spent by a request the
  lock refuses: the gate comes before every meter, so somebody refused never uses up what they would
  need once unlocked. On top of those, attempts at a share, a draft or a publish, refused or not,
  are held to 60 a minute together, counted right after the link check and before anything else in
  them is done, so that a stream of refused attempts costs no read of the store and no call to
  Mattermost. A draft refused because the stream's recording is still warming up or has failed, or
  the server is busy, and a publish refused because the server is busy or its store is not
  answering, give their allowance back.
- **A picture sent for a clip is checked before it is read, and again before it is decoded.** Before
  the server reads one for a published clip, it makes sure that the clip is there, has no picture,
  and is the sender's to give one to. The picture must be a WebP that does not move, or a JPEG, of at most 200 KB and 1280 × 720 pixels, a
  JPEG of at most 64 scans (a browser or a phone draws one in a single scan, and a progressive one has
  about ten), and only two are decoded at a time. The WebP decoder is the Go project's own, written in
  Go, and a fault in it is a refused picture. These are the only pictures the plugin decodes, but for
  the live previews while an admin has [the AVIF test](panel.md#trying-avif) on, which are decoded
  under the same limits, one at a time, and WebP photos in messages (below). Of the
  others people send — preview pictures, banners, looks, pictures for announcements — it reads no
  more than the header, and how many frames a moving one has.
- **The previews of WebP photos are the one thing of Mattermost's that the plugin writes.** When a message
  is posted, a lossy WebP in it that its author uploaded, and that is in no message yet, is read from
  Mattermost's own file directory, and its preview and thumbnail are made again
  ([why](panel.md#photos-in-messages)). Mattermost has decoded the same file with the same library when it
  was uploaded. It may have 64 MB and 40 million pixels at most, two are worked on at a time with forty
  waiting, and a message waits six seconds at the most. The paths are Mattermost's own record's, nothing
  outside its directory is opened, whatever a path or a link in it says, and only a JPEG that is already
  there, and is a smaller one of the same shape, is replaced. A fault leaves Mattermost's preview.
- **What makes pictures is only ever handed pixels.** WebP is made by Google's libwebp translated to Go,
  and AVIF, only while the test is on, by libaom run as WebAssembly in a sandbox (wazero) with no files,
  no network, no clock, at most 512 MB of memory and 30 seconds. Neither reads a picture anybody sent:
  the server decodes it first. Neither is loaded from the machine; both are copies kept with the source
  (`third_party/webp`, `third_party/avif`). A machine that lets no program run code it wrote itself
  (systemd's `MemoryDenyWriteExecute`), or whose processor is too old for it (a Raspberry Pi 4, say),
  makes no AVIF; the server's log says so once, and nothing else changes.
- **The pictures anybody may ask for are answered from memory.** The artwork (`/static/brand/...`)
  and announcements' pictures (`/static/announce/<id>`) are served with no session. A picture is
  read whole from the store once and kept, the artwork for a minute and an announcement's picture for a
  day, 16 MB of them in all with the least recently used going first, and everybody asking for one while it is read shares that read. "Not modified"
  is answered from the picture's `ETag` alone, and an address with no picture behind it is one small
  read that leaves nothing in memory. At most four announcements' pictures are read at once; up to a
  hundred more wait their turn, for two seconds at most, and past either the answer is a 503 that is
  not cached. The artwork takes no turns and waits for none of them. Every answer first looks at one
  small value in the store that an upload or a removal changes, and so does what `/access` and `/me`
  say of the emblem and the ghost, so either shows at once on every node of a cluster.
- **Every route under `/api/v1/admin/` requires `manage_system`**, and none of them asks for a bearer
  token, which is why the System Console works for a locked admin: the let-in list and unlinking
  somebody, the airtime export, import and status, and the settings backup, theme, brand, bot's
  picture, which account the plugin posts as, channel pictures,
  preview pictures, remembered titles, taking somebody's profile banner away, the app check's list,
  Twitch connections
  (disconnecting, blocking, 24/7 and Delete all Twitch data), Steam and Hytale connections
  (disconnecting, blocking and Delete all), clips (the list, each clip's
  video and picture, deleting, removing a picture,
  clearing reports, blocking and unblocking, resetting a score, and wiping a stream's recording),
  the sounds (the list, each sound's audio, deleting, blocking, **Check again** and **Start the board
  again**), and the push notifications' status, which counts phones by push server and names nobody.
  A `GET` there is answered only to a request carrying `X-Requested-With: XMLHttpRequest`, which the
  panel and every Matty put on what they ask for themselves, and is otherwise refused before anything
  is read. Two kinds of address
  need no such header. A clip's video and picture and a channel picture's preview are loaded as
  pictures and video, and cost what the panel's own cost. The files an admin saves (the airtime,
  levels and settings exports and the history cleanup's run log) can also be opened from the address
  bar or fetched with a command, and are refused to a request that says it is for something in a page,
  as a browser's pictures and Matty's do.
  The airtime status is counts and timestamps only, never the tables.
  The airtime routes touch this plugin's own KV documents and nothing else. There are three deliberate exceptions to
  "no key reaches a browser", all for system admins alone: the list of 24/7 channels' pictures, the Access card's list
  of everybody's streams (their names, never a token), and the one here: the airtime tables are *keyed by stream key*, so the export contains them. A system admin already has
  those keys — they are what **Stream names** is written in — and keying the export by the
  opaque handle instead would make a backup useless, since the handle is an HMAC under a
  per-installation secret and would not resolve after a rebuild. Nothing a non-admin receives
  carries a key.
- **User-triggered refreshes are coalesced** through a single-slot channel rather than a goroutine
  per request, so no endpoint multiplies load on the origin, the KV store, or every connected
  client's WebSocket.
- **Origin input is bounded**: stream count, MOTD length and every stream key are checked before
  anything is stored, signed or broadcast. A stream is left out when its key is over 256 characters,
  has a control character in it, begins or ends in a space of any kind, or begins with `Bearer` and a
  space, since a key is one stream's exactly as Broadcast Box lists it. It is not shown and
  earns no airtime, and the server log says so, once a day at the most and without the key. A key is
  linked only if it is up to 100 characters, letters, digits, `_`, `-` and `.` alone. Airtime an
  earlier version kept under a key of over 4096 bytes is left out whenever its table is read, and
  goes from the store with the next write of that table, which a month that has ended gets only from
  an import. A note over 4096 bytes, several times what the panel can save, counts as no note, and
  that is settled before anything else is done with it. When a stream began is passed on only if it
  is a time.
- **The list of who is live** is read with every text in it that is over those 4096 bytes left empty
  as it goes by, so a long entry takes no room from the others. At most 4 MiB of the list is kept
  that way, and 256 MiB of it read, in fifteen seconds at the most. Of a list that goes on past
  that, or breaks off, the streams that were read are shown and counted as ever. Every other stream
  keeps its last known card, and its streamer the live badge, for three scheduled reads that do not
  get to it, and its recording, What's on? and airtime are not ended for it at all. The panel and
  the server log say that the list was not whole for as long as it lasts. If a
  reverse proxy stands in front of Broadcast Box, let it hold request bodies on its API, other than the
  stream itself, to 16 KB, which is more than any note needs.
- **Recordings and clip pictures are bounded**: a recording for clips is held to a size on the disk
  and to a number of frames and sound packets in memory, 1,000 for each second it may hold. A clip's
  picture is made on the server from one frame at a time, of 4096 × 2304 at most by the count of
  blocks it is coded in, and a clip is marked as tried before its video is decoded, so its video is
  tried once unless it could not be read or the picture not stored.

`make check` runs `go vet`, `gofmt`, `go test -race`, a check that `plugin.json` and the compiled
`manifestVersion` agree, a check that the webapp is on the React Mattermost 12.2 ships, `tsc`, the
stylesheet checks, `build/check-away.mjs`, `build/check-twitch.mjs`, from 3.4.0
`build/check-accounts.mjs` (the Connected accounts rows, the Steam and Hytale popover rows, the
Playing line, the Disconnect line and the connect steps' timings), and from 3.2.0
`build/check-awards.mjs` (the awards beside a name and the plan card), `build/check-sounds.mjs` (the
soundboard's tiles, the upload's bytes and the loudness measure) and `build/check-mentions.mjs`
(@names in titles), and `build/check-squeeze.mjs`, `build/check-player.mjs` (the clip player) and
`build/check-reads.mjs` (what the panel reads of the server), `build/check-voice.mjs` (the In
voice row and the Talking from Matty card), `build/check-update.mjs` (the Updates card) and
`build/check-appcheck.mjs` (the Minimum Matty version editor and what **Results** says of the
minimum); `make e2e` runs the real-time recorder tests. A Go test reads every help text in `plugin.json`, the README, every chapter of this manual
and `LOCKDOWN.md`, and fails on any sentence that promises nobody outside is
contacted without naming Twitch, Steam, Hytale, UnifiedPush, ntfy and GitHub, or counts the cases and leaves one out, another on any that ties GitHub to **Look for updates** or to the plugin's updates alone without naming **Minimum Matty version**, and another on any that says the plugin never receives audio, which
was never quite true and is not a promise the soundboard could keep. The soundboard's player is tested
against a Mumble server made inside the test, on the wire. See
[Build from source](building.md#build-from-source).

## Signed releases

A release of Matty Plugin is signed with the two keys the Matty app is signed with: RSA 4096 and
ML-DSA-87, a post-quantum signature. Inside the bundle, `release/manifest.txt` lists every file of the
release with its SHA-256 and size, and beside it are the two signatures over the manifest's exact
bytes. The SHA-256 of the manifest is the release's identity, published with it. `build/checkrelease`
checks a bundle before it is installed, with the plugin's own code; see
[Build from source](building.md#build-from-source).

**The plugin checks itself** once, when it starts, against the two certificates built into it (never
one that travels with a release), and finds one of three things:

- **A signed release**: both signatures verify; the manifest is for this version and this server's
  platform; every file it lists is on disk with its size and SHA-256; and it lists what Mattermost
  loads, `plugin.json`, this platform's program and the web panel's bundle. There is no `plugin.yml`
  or `plugin.yaml` (Mattermost would read either in place of `plugin.json`), and nothing it does not
  list sits beside the web panel's bundle or in the `public` folder, both of which Mattermost serves.
  Other files it does not list are no failure, since Mattermost never reads them, but system admins
  are told about them among the panel's alerts: "This plugin is a signed release, and its folder also
  holds 2 files nobody signed.", with the first ten named and where to find them.
- **Not a signed release**: there is no `release` folder. Every development build is one, and so is
  any build somebody makes of their own.
- **Altered**: there is a `release` folder, and something about it or about the files is not as
  signed. The server log says so at a warning, naming the file, and system admins see it among the
  panel's alerts: "This plugin's files do not match the signed release they came with:", then why,
  then "It goes on running. Install the release again from its published bundle.", and where to
  look: System Console > Plugins > Matty > App check.

**Results**, in the App check section of the System Console, starts with a line on this: **This plugin** says "This
plugin is a signed release of Matty Plugin 4.14.0.", "This plugin is not a signed release: a
development build, or somebody’s own build of Matty Plugin 4.14.0." or, as an error, "This plugin’s
files are altered. They are not as the signed release of Matty Plugin 4.14.0 has them:" and why.
Under it is the SHA-256 of the manifest the server sent, worked out in the browser, to compare with
the one published with the release, and, for a release that is signed or altered, what the check
does and does not show.

The plugin runs in every state. Any signed-in reader can ask for the manifest and both signatures
(`GET /api/v1/release`), and **Matty checks them itself**, against its own copies of the two
certificates, with the phone's own cryptography: both signatures first, then the manifest, whose
version must be the one the server reports. It shows the result where it lists the plugin: "Matty
Plugin 4.14.0 · signed release (RSA + ML-DSA)", "· not a signed release", or "· release not
verified:" and why. A phone that cannot verify ML-DSA-87 reads "not verified", never "signed" on the
RSA signature alone. An unsigned or unverified release goes on working, in the app as in the panel.

What it shows, and what it cannot:

- **It shows which release a server presents, not what code it runs.** A plugin holds no secret. A
  server program somebody altered can skip its own check and hand out a genuine release's manifest
  and signatures, which are public. It is evidence for the honest case, a server running what it was
  given, not a lock.
- **An older genuine release still reads signed**, for its own version. The check says the files are
  a release made with Matty's keys, not that they are the latest one.
- **Nothing is fetched to decide it.** The certificates are built into the plugin and into the app.

The same check, made stricter, is what [Plugin updates](updates.md) holds a downloaded release to
before it hands the bundle to a system admin to install: against the same two certificates, for
exactly the version looked for, with no file the manifest does not list.

## The app check

System Console > Plugins > Matty > **App check** decides whether this server asks Matty to prove that
it is the official build, on Android's word rather than its own. It is the other half of a signed
release: the plugin shows the app its release, and the app proves itself to the plugin.

**How it proves itself.** When Matty opens it asks the server for a challenge, good for five minutes
and for one answer, and kept for that session only. It makes a fresh key in the phone's Keystore
(StrongBox where the phone has one) with an attestation challenge derived from that one, the address
it reached the server at and the person's id; sends the server the key's certificate chain; and
deletes the key. In that chain the phone's secure hardware and Android say which app asked for the
key, which certificate signed that app, and how the phone started. The server spends the challenge,
derives it again from its own Site URL and the session's user, and passes the app only when:

- the address the app reached is the Site URL's;
- the chain ends in one of Google's three hardware attestation roots, every certificate is signed by
  the next, only the first carries an attestation, and none is on Google's list of revoked
  attestation certificates as the plugin carries it;
- the key was made in the secure hardware (a trusted environment or StrongBox), with this server's
  challenge;
- the bootloader is locked, and the system is verified or signed by a key the server
  accepts: GrapheneOS's, built in, or one an admin lists in **More verified-boot keys**;
- the app is exactly one package, `ceo.villa.matty`, signed with Matty's RSA certificate
  (`E5:52:50:BE:…:27:3C`) or one an admin lists in **More signing certificates** (for people who run
  a build of their own).

**Check the Matty app** is **Check, and show the result** (the default: the person and the admins
are told what was found, and nothing is refused), **Off**, or **Check, and refuse a Matty that fails**.
With refusing on, a request that says it is Matty (by its User-Agent) from a session that has not
passed is answered `403` on every route but the few its lock screen needs, taking its own push
registration back (`DELETE /me/push`) and leaving voice (`POST /voice/leave`), with the reason: "Matty answers only the official Matty app,
and this copy has not been checked yet.", "… has to be checked again: this server's rules for the
check have changed." or "… did not pass the check." and why (a server with a name of its own says
that name first). The web panel is not refused by it, unless **Refuse browsers and other programs**
is on ([below](#browsers-and-other-programs)).

A verdict belongs to one session and lasts 30 days or until the session ends; Matty proves itself
again after an update. A verdict given for a certificate or a boot key an admin has since taken off
the list, or under an older copy of the revocation list, no longer counts. A failed verdict is
judged again whenever the rules change: once an admin lists or takes off a certificate or a boot
key or changes the Site URL, or a release with another copy of the revocation list is installed,
it no longer counts. Whenever an admin changes the check's setting, either of its lists or the Site
URL, every open Matty is told at once: it asks the server again, and proves itself again if its
verdict no longer counts.

Admins see the verdicts in the same section, under **Results**, after the line on this plugin's own
release (see [Signed releases](#signed-releases)). **Matty apps** counts them ("3 sign-ins of 2
people: 2 verified, 1 not verified"), says in a line what the setting does now and what a verdict
is worth, and lists every sign-in whose verdict has not expired, newest first: the person, **Verified**,
**Not verified** or **No longer accepted**, when, the version the app said as it proved itself
beside its version code as Android attested it ("Matty 0.1.33 (34)"), and the server's reason for
any that is not verified. Past 20 there is **Show all**, and **Refresh** reads the list again;
nothing on it is saved. For each session the server keeps whether it passed and why not, when, the
app's version code, the version the app said as it proved itself, the phone's security level and
boot state, and what the app says of itself, labelled as its own word: nothing that tells one phone
from another of the same model and system. The card shows the first five of those, not the rest.
From 4.14.0 the server also keeps, while **Give achievements** is on, who has proved which of Matty's two
official apps and when, for good: that is their [achievement](awards.md#mattys-official-apps), which
everybody sees, and it is on no card here.
A pass kept without the version the app said counts as needing a fresh check, which the card says,
and the app proves itself again by itself. The two requests that prove it are held to 10 a minute
each.

What it shows, and what it cannot:

- **It proves the RSA certificate, not the post-quantum one.** Android attests only the first
  certificate of an app's signing history, which for Matty is its RSA certificate; the ML-DSA-87
  certificate that signs it now is never attested. The post-quantum signature protects installing
  and updating Matty on the phone, the plugin's own release carries one (above), and Matty checks
  its own signers on itself (Settings says "This copy of Matty is not the official build." when
  Android's record of them is not Matty's pair). It cannot be proved to a server.
- **It recognises the official app; it cannot wall out a program that hides what it is.** Nothing
  Mattermost gives a plugin tells the web panel from any program holding a session, so refusing
  stops honest copies that were altered or rebuilt, not a determined impostor that never says it is
  Matty.
- **It holds only while the phone is intact**: its secure hardware not broken into, its factory
  attestation key not leaked and not yet revoked, and Matty's RSA signing key safe.
- **A phone has to have a locked bootloader**, and a system that is verified or signed by a key the server accepts. A genuine Matty
  on a phone with an unlocked bootloader, or on a system signed by a key nobody listed, fails.
- **Nothing is fetched.** Google's list of revoked attestation keys (as of 2026-12-28) and
  GrapheneOS's keys (as of 2026-04-20) are copies shipped with the release; a newer copy comes with a
  newer release. The server asks Google nothing about anybody's phone.
- The development build of the plugin, which starts only where Mattermost's Site URL is the machine
  it runs on, also accepts an emulator and a debug build, and marks such a verdict **Development**
  on the card. None of that is in a release build, and a test proves a release build refuses an
  emulator's chain.

### Matty on computers

Matty Plasma, the Linux desktop app, answers the same challenge with a proof of its own, since a
computer has no Android to vouch for it. It sends the manifest of the signed release it was installed
from with both of Matty's signatures, and signs the challenge, this server's address, the person's id and
that manifest's digest with a key that computer made and keeps. This server checks both signatures
against the two certificates it has built in, that the release is one of the desktop app and of the version
the app says, and the key's signature. **Matty on computers** decides who passes then:

- **No computer passes the check**, the default.
- **A signed Matty, on a computer approved below**: the computer's fingerprint must be in **Approved
  computers**. One that is not there is told its fingerprint, and **Results** shows it under the
  person's name. Ask the person before adding it, since anybody signed in can offer a key.
- **Any signed Matty**: every computer that shows a signed release.

What it shows, and what it cannot:

- **A signature is on the release, not on what runs.** The manifest and its signatures are in every
  copy of a release. A changed program can copy them out and send them, and this server cannot tell.
  **Any signed Matty** therefore keeps out unsigned builds, and nobody who tries to get past it.
- **An approved computer is known by its key.** The key is in no release, so another computer cannot
  pass with a copied manifest. It says which computer asks, for as long as the key stays there.
- **Nothing tells what an approved computer runs.** Whoever controls a Linux computer can change its
  programs and read its keys. Even a TPM would only keep the key from being copied off, unless the
  whole system, from firmware to app, were measured as it starts and held to a list, which a usual
  Fedora is not set up for.
- Taking a fingerprint off the list, or choosing the default again, stops that computer's requests
  at once.

From 4.14.0 a signed Matty Plasma also earns its person an
[achievement](awards.md#mattys-official-apps), also on a computer that is not approved. While no
computer passes and a Matty that fails is not refused, the app sends its proof once for that alone: the
server checks it as above, answers that it accepts no computer, and keeps nothing of it but the
achievement.

A release of Matty Plasma is signed on the machine that holds Matty's keys, with
[`build/sign-plasma.sh`](building.md#sign-a-release-of-matty-plasma).

### Browsers and other programs

A refusal that goes by what a request says of itself does not stop a program that says nothing. With
**Refuse browsers and other programs** on, beside **Check, and refuse a Matty that fails**, this
plugin answers only sessions that passed the check. That closes the web panel to everybody, admins
included: "Matty is open only in the official Matty app on this server, not in a browser or another
program." The System Console goes on working for system admins, so that it can be switched off again.

It holds the plugin's API. The list of who is live is sent by Mattermost to every open client, as
before, and shows there without anything that plays. The connect pages of Twitch, Steam and Hytale,
opened in a browser, go on working. Chat and files are Mattermost's, and no plugin setting closes
them; [the GIF picker](pictures.md#the-gif-picker) belongs to chat, and goes on finding GIFs through this
server for everybody signed in.

## Settings from Matty

System admins can change these settings in Matty Plasma too, from 4.10.0. The route asks for
`manage_system`, as every admin route does.

- **Passwords and keys are never sent out.** The app learns only that one is saved, and can replace
  or remove it. It sends the settings that were changed and no others.
- **A change that would lock somebody out asks first.** Under **App check**, a change after which the
  Matty that asks would be refused, or browsers would be, is saved only once the admin confirms it.
  The System Console goes on opening for system admins after either, and is where to undo it.
- **Two admins at once.** A change made from settings that somebody has changed since is refused,
  rather than undoing theirs.
- **Logged.** The server log names the admin and the settings that changed, never their values.
- **Kept in the System Console:** the birthday list and the cards that do something other than hold a
  setting, such as the app check's results and the settings backup.

## A minimum Matty version

**System Console > Plugins > Matty > App check > Minimum Matty version** is the oldest Matty this
server answers. It is one of three choices:

- **No minimum**, the default.
- **The latest release of Matty**: the newest release of Matty, which this server asks GitHub for.
  Every new release becomes the minimum as soon as this server sees it, and a Matty not yet updated
  to it is refused until it is. Until this server has an answer, no minimum is in force.
- **This version or newer**, with a box for a version such as `0.1.33`. Saved with the box empty,
  it is no minimum.

The setting keeps `""`, `latest` or the version. A stored value that is neither (put in some other
way than this editor) counts as none: the editor shows it as it is, under **This version or
newer**, and **Results** says under **Matty apps** that it counts as none. **Results** says what is
in force there: "The oldest Matty this server answers: 0.1.33." for a version; "The oldest Matty
this server answers: 0.1.33, the latest release. Last looked:" and when, for the latest release
known; "Minimum Matty version is the latest release, and this server does not know it yet, so no
minimum is in force." before the first answer; and then what it goes by (below).

**The latest release.** While the setting is the latest release, and only then, this server asks
GitHub for the newest release of Matty: one `GET` of
`https://api.github.com/repos/vvilla-01/matty/releases/latest`, with the same client, headers, time
and size limits as the look for the plugin's own release, of which it reads the tag, whether the
release is a draft or a prerelease, and the names of its files. The newest Matty is the tag
`vN.N.N` of a release that is no draft and no prerelease and holds the app, `matty-N.N.N.apk`. It
looks once a day, once when a save makes the setting the latest release, once when the plugin
starts with it so and no version known yet, and when an admin presses **Check now** under
**Results**, at most once a minute for the whole server: several nodes make one look. **Look for
updates** has nothing to do with it, and with the setting blank or a version Matty's repository is
never asked. [`LOCKDOWN.md`](../LOCKDOWN.md) says what is sent and kept.

What it found is kept for the whole server. A look that fails keeps the version known before, and
**Results** shows the trouble and when under the line: "GitHub could not be reached.", "GitHub
answered 503.", "The newest release of Matty holds no app to install yet." or, once a version was
known, "GitHub says Matty has no release." A look that finds an older version than before takes
it: the minimum follows what GitHub says is the latest. Every node answers a new minimum within
seconds, the Mattys below it are taken out of voice, and every open client is told once.
**Check now** is refused while the setting is anything else ("Minimum Matty version is not the
latest release. Choose it above and save first.") and within a minute of the last look anybody
asked for ("Somebody looked less than a minute ago. Try again in a minute.").

What it does:

- **It stops the plugin's own routes.** Matty says its version first in every request it makes
  (its User-Agent, `Matty/0.1.32 (Android 17; Mattermost client)`; a debug build's `0.1.32-debug`
  counts as `0.1.32`). A request from a Matty older than the minimum, or one whose version cannot be
  read, is refused on every route of the plugin's API but the few it needs to show why (`/access`,
  `/me`, `/release`, the app check's two, taking its own push registration back and leaving voice),
  with "This server needs Matty 0.1.32 or newer. You have 0.1.31." It is refused before the app
  check is asked. The panel's own files and the Twitch, Steam and Hytale connect pages are outside
  it, as they are outside the app check.
- **With Check, and refuse a Matty that fails, it goes by what the phone proved.** When a Matty
  proves itself, the server keeps the version it said in that request beside the verdict: the app's
  word at the moment Android vouched for the app, which is as far as a version can be proved, since
  Android attests the package, the certificate and the version code, never the version's name. A
  session whose verdict carries a version older than the minimum, or none, is refused after the two
  refusals above with "Matty answers only the official Matty app, and this copy has to be checked
  again: this server needs Matty 0.1.33 or newer, and this phone last proved Matty 0.1.32." (without
  the last part when no version was kept). A Matty that was just updated proves itself again at
  once, because its version code is no longer the verdict's, and passes; when that first proof comes
  to nothing (no network), it stays refused until the person taps Try again or Refresh, or until the
  app tries again by itself, about ten minutes later. A session that only says a newer version
  never passes. **Results** then says "The minimum goes by what each phone proved in its check."
- **It ends their voice.** The plugin keeps the version each Matty in voice through this server
  joined with. When a minimum comes into force, or is raised, every one that does not meet it is
  taken out of voice and shown the same sentence; with refusing on, so is every one whose session
  proved an older version, with the sentence above. Clearing the minimum ends nobody's voice.
- **It tells the app.** The minimum is in every `/access` answer, for everybody, whatever **Check
  the Matty app** is set to, and every open Matty is told at once when it changes. Matty 0.1.32 and
  newer, when they are older than the minimum, close this server with a page that cannot be
  dismissed: "Update Matty", the minimum and the version they are, **Get the update**, **Check
  again**, and the ways to another saved server and to sign out. It goes as soon as the minimum
  allows that version, or the app is updated.
- **Matty 0.1.31 and older know nothing of it.** Their requests for streams, clips, voice and the
  rest are refused, so their panel says "Can't reach Matty" (or this server's name for the plugin)
  until the server next sends the list of who is live, which goes to every open client; they then
  show the list but cannot play from it. Chat goes on as before.

What it does not do:

- **Without refusing, it is the app's own word.** With **Check the Matty app** at **Off** or
  **Check, and show the result**, a changed copy can say any version, and **Results** says "The
  minimum goes by what each Matty says of itself, so a changed copy can say any version. With Check
  the Matty app at “Check, and refuse a Matty that fails”, it goes by what the phone proved." With
  refusing on, a copy that says it is Matty and is not the official build is turned away whatever
  version it says; nothing stops a program that does not say it is Matty at all.
- **It does not touch push notifications.** A Matty that registered for them before the minimum
  keeps receiving them.
- **It reads a computer's version as a phone's.** Matty Plasma has version numbers of its own, so a
  minimum meant for phones may refuse every computer or none.
- **It does not touch the web panel**, or anything else that does not say it is Matty, and it does
  not touch Mattermost itself: chat, and everything else that is not this plugin's. No session is
  ever revoked.
- **A version above the newest Matty turns every Matty away**, until it is lowered.

## Last online

**Off unless an admin switches on Access > Show when people were last on.** While it is on, this
server notes when each person was last connected to Mattermost, from any app: the web, the desktop,
a phone, Matty. Matty shows it on their profile as "Last online", the newer of this and the time
Mattermost keeps, also for people who set themselves to appear offline, whose own status Mattermost
stops updating. It is shown only while somebody's status is offline, and never for bots or for
yourself.

- **What counts**: a WebSocket connection from when it is signed in, whether it signed in as it
  opened or just after, and its closing when the same node saw it signed in, a post or a reaction
  made from a session (not one from a webhook or a bot), signing in, and a request to this plugin
  from somebody's own session (not a personal access token or an OAuth app). While somebody has a
  signed-in connection open, their time is now. Bots are never noted.
- **From when**: it counts from when the setting, or **Deactivate inactive accounts**, is turned on, or
  the plugin starts: somebody already connected then is noted at their next connection, post, or use
  of the panel or Matty.
- **What is kept**: one time a person, to the minute, in the plugin's key-value store as
  `seen_<user id>`. Each server node notes it in memory and writes it at most once every five
  minutes a person, the newest time winning, so two nodes may differ by up to five minutes.
  Deactivating an account deletes its time; a node that finds it written again for a deactivated
  account deletes it, and it is never answered for one.
- **Who sees it**: everybody signed in who is not a guest, through `GET /api/v1/people/seen?id=`.
  A guest account is refused, and so is everybody while the setting is off. A bot or a deactivated
  account answers no time.
- **While Deactivate inactive accounts is on**, the same is noted and kept, also with this setting off,
  because the plugin has to know who has been here. It is answered to nobody until this setting is
  turned on. See [Inactive accounts](inactive.md).
- **Off**, with that off too, notes nothing and answers nothing, and Matty shows what Mattermost keeps. Turning it off
  forgets nothing already kept, and each node lets go at once of what it held in memory; switching
  it on again goes on from there.

## Free times

From 4.14.0 people can enter when they are free and when they are on holiday, for
[When everyone's free](up-next.md#when-everyones-free). Nobody has to, and somebody who has not is not
counted.

- **What is kept**: the days and times of day they are not free, which is what the panel and the apps turn a
  week of free times into, the holidays, the time zones and when they were saved, for at
  most 100 people, in one document in the plugin's key-value store, `work_hours`. It is in a backup of
  Mattermost's database like everything there, and whoever can read the database can read it. A
  document that cannot be read, because it is damaged or from a later version of the plugin, is set
  aside once as `quarantine_work_hours`, and **Remove my free times** does not reach that copy.
- **Who sees them**: the person themselves, through `GET /api/v1/me/hours`, which answers its own caller and
  nobody else. No other route gives them, not to a system admin either, and nothing of them is
  written to the log or to the settings backup.
- **What others see**: linked people, and members while Let everybody in is on, see whether somebody is free at a
  time, whether they are away on holiday then, and what their clock reads, which Mattermost shows on
  a profile as well. For a holiday entered as **Free** in another time zone it is the clock there. For one
  entered as **Away** no clock is given and no time zone is kept, so nobody is told where they are. Why
  somebody isn't free is not said: work, another plan and the night look the same. Asking about one
  time after another does add up to a picture of when somebody is free and on which days they are on
  holiday, as asking them would; that is what the feature is for, and sixty questions a minute is the
  most. A picture in a post cannot ask in a reader's name.
- **The achievement** (4.16.0): while **Give achievements** is on, everybody who sees the awards sees who has [added
  their free times](awards.md#adding-your-free-times). It is worked out from who is in the document, and says
  neither what they entered nor when.
- **In the snapshot**, which everybody signed in is sent, there is one random word that changes when anybody's
  hours do. It is not made from the hours, so it says nothing about them, or about whose they were.
- **Taking them away**: **Remove my free times** in the editor deletes them at once. So does unlinking, one's own or by
  an admin, unless the person is still a member. An account that is deactivated is not counted, and
  its hours are dropped once it is deleted for good and the room is needed. While somebody has
  neither a linked stream nor Let everybody in, their hours are kept and not counted, and
  `DELETE /api/v1/me/hours` still removes them.

## Pictures from other sites

With **Keep copies of pictures from other sites** on (off by default), what somebody posts decides
which address this server asks. That is worth attacking, since a server can often reach what an
outsider can't, so this is what stands in the way. [Pictures from other sites](pictures.md) says how
it is used.

**Where a request can go.**

- Only `https`, on port 443, to a host given by name; an address posted as `http` is asked over
  `https`. So whoever answers has to have a certificate for the name before they are asked for
  anything, and a stranger's name that leads to a machine of yours gets nothing from it. No other
  port, no IP address in place of a name however it is written, no user name in the address, no name
  that can't be public (one without a dot, `localhost`, `.local`, `.lan`, `.internal`, `.home.arpa` and
  every other ending that no public site has).
- The connection is checked, not the name: once a name has become an address, and again for every
  connection, the address has to be one of the public internet's. Loopback, private and link-local
  networks, a cloud's metadata service, carrier networks, and the IPv6 forms that hide such an address
  are refused as the connection is made, so a name server that answers differently the second time
  changes nothing. Of a name with many addresses, four of each family are tried.
- Nor is it asked for anything of this server's own that is public: the hosts of Mattermost's Site URL,
  the Broadcast Box URL, the public watch URL, the WHIP address, the voice server and **Address for
  phones**, whatever public address those names lead to (for IPv6, the whole /48) or led to within a
  day, the networks this server is on, and the addresses you list in **Sites to leave alone**. The
  names are looked up again every minute. If one of them can't be, nothing is fetched until it can,
  and the server log says which it is.
- Nothing is asked over IPv6 unless this server has a public IPv6 address itself. In a container
  without one, the way out is the host's, and so are the neighbours it leads to.
- A redirect is held to all of this again, leads to `https` or nowhere, and five are the most. No
  proxy from the environment is used.
- For a GIF at one of GIPHY's own hosts, in a size it has as a WebP too, [its WebP at the same
  host](pictures.md#giphy) is asked for first, and the GIF only when that is missing, stands still or can't
  be kept. When GIPHY doesn't answer, it isn't asked again for the GIF. Those can be two requests one after
  the other, each held to everything here; as one of the 300 a minute below they count once, and what both
  bring is counted.

**What a request carries.** A `GET` with a fixed `User-Agent` and the kinds of picture that are taken,
and, about a copy that is past its time, the `ETag` and the date its site gave with it. No cookie, no
session, no referrer, nothing about the reader. Each connection is used once. Certificates are
checked, from TLS 1.2 on.

**What an answer can be.** A GIF, PNG, JPEG or WebP by its first bytes, whatever it says it is; never an
SVG, a page or anything packed. At most 20 MB and 30 seconds; one that brings less than 64 KB in eight
seconds is given up, and so is one that takes 1 MB more on the way than the picture and a quarter of it.
A picture that its site, or a redirect that leads to it, marks as private or not to be stored is not
copied. One whose end can't be told from a connection that broke off is asked for again after an hour.
It is never decoded here, so a picture made to break a decoder has none to break on the server. Everybody's
app decodes it, as it would have without this.

**What is left out of a copy.** The server goes through the file once, as it comes in, and writes down only
the parts it takes to show the picture: the compressed picture as it is, and its size, colors, orientation and
timing, which it writes anew. Everything else is left out, also what no list knows, so hidden data never
reaches the disk: where and when a photo was taken, the camera, texts, comments, thumbnails, what stands behind
the picture's end. A color profile is taken apart and put together from the numbers it takes, or left out. This
is the one place where something in the file is unpacked: once for a picture, up to 4 MB, and for two pictures
at a time. A file that is broken where it has to be followed to tell the picture from the rest is refused; elsewhere, what
doesn't belong there is left out, or the picture ends there. Somebody who wants to can still hide text: inside
the packed data that draws the picture or directly behind it, before the mark that ends the picture or in a
JPEG without one, and in tables that unpack it or say what its colors are, where some entries may have no use.
To find that takes drawing the picture. [More about it](pictures.md#hidden-data-and-names), with what it
doesn't cover: pictures without a copy, and what is in the picture itself.

**What a reader gets.** The cleaned bytes, with the type they have, a name to save them under that says
nothing, `nosniff`, a `Content-Security-Policy` that lets nothing run, and
`Cross-Origin-Resource-Policy: same-origin`. Only for somebody signed in, and, where Mattermost is served over https, not for a request made by another site's page: only then
does a browser say whose page it is. Whether an address is not allowed, has nothing or is no picture,
the refusal is the same sentence; a site that is too slow gives another, and how long an answer takes
says something too (below). How long the answer may be held is the same for every copy, so it doesn't
say when somebody first looked at the picture.

**How much.** One person can ask for 240 pictures a minute that they were not given before, with 24
unanswered at a time, of which six are being fetched. They can have 512 MB an hour fetched, counted by
what came over the network, whether or not a picture came of it. That is on average: a first hour can
take twice as much, and what goes over, since a size is known only at the end, comes off the next
hours. It is always whoever looks who pays, not who posted: also for asking a site again about a copy
that is past its time. Sites under one registered name (all of `example.com`) are together asked at
most 300 times a minute and for eight pictures at a time; where a provider gives everybody a name under
its own, as `github.io` and `duckdns.org` do, each of those is a site of its own. The server fetches 32
at a time, and once half of that is taken it begins another only for somebody who has none under way,
so it takes many people with slow pictures to fill it. A picture many people want at once is one of
those, not many. A picture that failed is not tried again for between two minutes and an hour. Past
any of these the app loads the picture as it did before. The copies stay within **Space for copies
(GB)**, and none is made while the disk is nearly full. What one person has fetched, and nobody else
looked at, makes room first.

**What is written down.** A copy's name on the disk is 128 bits of an HMAC-SHA-256 of the picture's address,
made with a secret of this server's: 256 random bits, in the plugin's key-value store as
`kept_pictures_secret`. So the server finds the copy of an address, and neither the name nor what stands in
front of the picture tells somebody who has only the files whether a guess at an address is right. The picture
can, if they load that address and compare. (In 4.12.0 the name was a hash without a secret: as long, but anybody who knew
the address could work it out.) The name a browser saves the picture under is made in the same way and is
another one. In front of the picture, the file has what the server knows of the copy, encrypted (AES-256-GCM)
with the same secret and always the same length: the name of the site and the IP address it was at, so that a
copy can be told when either comes on the list, hashes of the address, and times. The address itself, which
can hold a token, is in none of it. Whoever has the database and the files has all of this; whoever has only
the files has the pictures, which are not encrypted, and roughly when each came and was last looked at. The
plugin's log never has an address. Mattermost's has: its own image proxy writes down each picture it could not
fetch.

**Which messages show a picture** is not written down anywhere. To remove the copies that none shows any
more, the plugin goes through the text of all messages in Mattermost's database once a day, those of
direct messages among them, with the previews of links, the headers, purposes, banners and bookmarks of
channels, drafts, scheduled messages, and what people and bots say of themselves. It takes the addresses
in them, compares their hashes with those in the files, and forgets both; all it notes is when it last
did so. It only reads there, 2,000 messages at a time with a rest after each page, as long as the page
took but a second at most, and at the end once more what was written meanwhile. What a member writes
can keep a copy, and costs no more time than its length. A copy can go although something still shows the
picture, where an address is written in a rare way or a preview is not on record; the next look fetches it
again.

What remains, and is so by design:

- Somebody signed in can make this server ask any public web site for something, within the limits
  above. The site sees this server's address. The limits go by the name in the posted address, so a
  site that other names or redirects lead to can be asked more often, up to what the server does in all.
  Checking a site's certificates costs some of this server's processor each time, which is within those
  limits and not counted by itself.
- Whoever posts the address of a picture on a site of their own learns when somebody here first looked
  at it, though not who. Without the copies they would learn it of everybody, with their address.
- A site of yours elsewhere that lets this server's address in without signing in answers it for
  everybody here. List such a site.
- Asking for a picture tells, by how quickly the answer comes, whether somebody here has looked at the
  same address before, though not who or when. Each such question takes from what the person may ask
  for, and where nobody had looked it is a fetch, after which there is a copy. It is no fetch while the
  server makes none for that site: when the disk is nearly full, or when the site has been asked for its
  300 pictures that minute, which two people together can see to. In the same way some of the names this
  server keeps away from can be guessed: they are refused at once.
- As a copy stays only while something shows the picture, asking again some days later tells in the same
  way whether a message here still has the picture's address, or a link that shows it: also one in a
  channel that whoever asks is not in, a draft, or a scheduled message. It takes knowing or guessing the
  address, or the part of it up to an "&", and tells neither where the message is nor whose. Addresses
  are compared by their host, and by the letters and digits of the rest. It works only where there is a
  picture, or a public page whose preview has one.
- Two people together can have so much fetched, and look at each other's, that everybody's copies make
  room for theirs. The pictures then load as they did before, or are fetched again.
- A public address of yours that none of the names above lead to **as seen from this server** is
  somebody else's as far as it can tell. This is so when your names lead to an address of your own
  network, with a name server of your own or an entry in a container's hosts, and when they lead to a
  service such as Cloudflare in front of you, unless **Address for phones** has the address, as it does
  where people talk from Matty. Anybody who can post can then have this server open a connection to port
  443 of that address from the inside, where a router or a proxy may trust it more than a stranger. It
  is sent a request only if what answers there has a certificate for the name that was posted: for
  another name of yours, but not for a stranger's. **Add your public address to Sites to leave alone**
  (the address itself: a name there stops only that name), or keep the Mattermost server from reaching
  it in the firewall.
  - With an address that changes, only the firewall rule covers the first minutes after a change, and an
    address on the list is out of date from then on.
  - A server with IPv6 doesn't know its router's own outside IPv6 address, and one in a container
    doesn't know the network its host is on: list those too.
  - The server log says so once when no name leads to a public address. That is a hint, not a check: it
    can't tell that a name leads to such a service, or to a voice server that is somebody else's.

**Mattermost's own image proxy is not held to any of this.** Browsers need it on to use the copies
([how](pictures.md#switching-it-on)), and it is then asked for everything the plugin refuses, from the
same machine and under Mattermost's rules. It refuses private addresses, but not this server's own
public one, it asks over http, on any port and at addresses given as numbers, it has no limits, it takes no
hidden data out of a picture, and it knows nothing of **Sites to leave alone**.

- **It hands back what it finds, not only asks for it.** Whatever your reverse proxy or router shows at
  your public address to a request from the inside and not to one from outside, any member can read
  through it, if it is labelled as a picture. The ways to be sure are a reverse proxy that trusts the
  Mattermost server's address no more than any other (no allow line for it or for the network it is on),
  a firewall rule that keeps the Mattermost server from your public address, or `@mattermost_image` in
  the lines below answering `return 404;`: browsers then show the pictures there are copies of, and no
  others.
- Its answer to a picture it could not fetch says why, which names what a name on your network leads to
  and whether a port is open. The lines in
  [`examples/npm-picture-copies.conf`](../examples/npm-picture-copies.conf) keep that answer from
  browsers.
- Link previews, which are on in Mattermost by default, already ask in the same way, and with
  **Send push notifications to Matty** on, a push server at your public address is reached at port 443.
  Only a firewall rule for the Mattermost server keeps an address safe from all four.

## The GIF picker

With **Load the GIF picker through this server** on, as it is until an admin switches it off, anybody signed
in can have this server ask GIPHY for a search, for what is trending, and for the previews.
[The GIF picker](pictures.md#the-gif-picker) says what for. What holds it to that:

- **Nothing a member types decides which server is asked.** It is `api.giphy.com` for a search, and for a
  preview an `https` address at `media.giphy.com`, `media` with a number, or `i.giphy.com`, on the usual port,
  that ends in `.gif` or `.webp`. Certificates are checked, from TLS 1.2 on. A search follows no redirect, a
  preview only one to another such address. A proxy from the environment is used, unlike for the pictures people
  post: which server is asked is known here before any proxy is.
- **What GIPHY gets** is the key, the words, the language, the rating and the place in the list, each checked
  for its form, and a fixed `User-Agent`. No cookie, no address, no referrer, and not the number that its library
  gives each browser.
- **The key you enter** (**GIPHY API key**) goes to `api.giphy.com` and to nobody else. It is in no answer, in no
  log line and in nothing that everybody is told, and the settings page in the apps never shows it. Only a settings
  backup that an admin makes with the passwords has it. What comes with a
  request is the key Mattermost hands to everybody who signs in, or somebody's own. Whoever is sent on to GIPHY
  because the setting is off is sent with the key they came with.
- **What a reader gets** is made anew from GIPHY's answer: the names, the sizes and the addresses of the
  pictures, each only where it is one of GIPHY's. Its advertisers' addresses and what its library reports with
  are left out. A preview has to be a GIF or a WebP by its first bytes, of at most 6 MB, and goes out with
  that type, `nosniff`, a `Content-Security-Policy` that lets nothing run and
  `Cross-Origin-Resource-Policy: same-origin`. A request made by another site's page gets nothing.
- **In a browser, only a picker searches.** A search counts as the reader's own, so a browser's is answered when a
  script asks for it, as the picker does. There, a picture in a message or an address that is opened gets a 404, and
  GIPHY is not asked. An app's request does not say what it is for, and is answered as a search.
- **How much.** On average, one person can search 120 times a minute, and load 900 previews a minute and 1 GB an
  hour, 200 unanswered at a time and eight being fetched. Somebody who asked for nothing before can have twice
  that in the first minute or hour. The server fetches 48 at a time, and once half of that is
  taken it begins another only for somebody who has none under way. What is in
  memory, from when it is fetched until it has been read, is held to 48 MB a person and 256 MB in all.
- **Nothing is logged.** An error names neither the search nor the key.
- **What is kept** ([Keeping results and previews](pictures.md#keeping-results-and-previews)) says nothing of who
  searched. Results are in memory only, at most 8 MB of them for a day at most, and are found again only by the same
  words, key, rating and language. A preview's file is named by a hash of the GIF's id and size, and holds
  what GIPHY has at the address made of those two alone, so nobody can have another picture put in its
  place by making up an address. A checksum in the file tells one that was broken off. All of it goes when it is
  switched off.
- **When GIPHY can't be reached, or refuses, the picker stays empty.** Nobody is sent to GIPHY instead, except
  while the setting is off: a browser page whose picker was open before is then sent on to GIPHY.

What remains:

- Somebody signed in can use up the key's searches for everybody, yours as well as Mattermost's.
- A preview is a picture, so its address is answered wherever a picture is shown, in a message too, and counts
  towards what whoever looks at it can load in an hour.
- While results are kept, an answer that comes at once tells whoever searches that somebody here has searched for
  the same within hours, though not who. Switch keeping off if that is too much.
- Whoever can read the reverse proxy's access log can read what people searched for
  ([how to leave it out](pictures.md#the-gif-picker)).

## Notes and limitations

- **Coming back after a reply leans on Mattermost's own internals**: the shape of its side-panel
  state, three action names and a few element ids, all unchanged from 9.0 to master and pinned by
  `build/check-away.mjs`. If they change, the panel stops coming back by itself and simply behaves as
  it did before 2.11.0 — it never acts on a side panel it does not recognise.
- **Popped-out side-panel windows are unaffected** by coming back and by the small player; a
  popped-out channel comes back without the small player.
- **Streams kept connected out of sight still count.** While the panel is pushed aside, its streams
  stay connected for at most a minute (four minutes and a minute for the small player's, while the
  player cannot be seen), and for that long they still count as viewers on Broadcast Box, still
  show your face on those Live now cards, and still add to your [Top Snoopers](awards.md#top-snoopers) hours.
- **Remote viewers need Broadcast Box to advertise a reachable address.** The plugin relays the
  SDP, but the ICE candidates in Broadcast Box's answer decide where media flows. If viewers
  outside the LAN cannot play, set `NAT_1_TO_1_IP` (and a reachable UDP port) on Broadcast Box. The
  Clips recorder ignores `NAT_1_TO_1_IP` and records over the LAN address whatever it says.
- **The server's name and icon live in the panel and the App Bar, not the team sidebar.** Mattermost
  exposes no hook for the team sidebar header; putting it there would mean injecting global DOM, which would not cleanly
  revert when the plugin is disabled.
- **No went-live posts.** This plugin shows who is live; it does not post "X went live"
  messages. Announcements ([announcements.md](announcements.md)) are the admin's own posts, not live
  alerts. Went-live posts are a natural next feature: Broadcast Box's `WEBHOOK_URL` would drive them
  event-driven rather than by polling, and the receiving endpoint would need to validate the
  source IP since the callback is unauthenticated.
- **Twitch live polls; it does not subscribe.** EventSub would tell the plugin when somebody goes live
  but not their title, category, viewers or picture, and its webhooks need a public https address.
  So a Twitch card can be a minute or two late, and removing this server's Twitch application in
  Twitch's own Settings > Connections does not disconnect anybody here: the plugin keeps no token, so Twitch has nothing to
  tell it. Disconnect, which works whatever the switch says, and the daily name check are the ways
  out. In a Mattermost cluster each node asks Twitch, as each node polls Broadcast Box.
- **Twitch's player only runs on https at port 443, under a name**, never on a Mattermost reached at
  `:8065` or by address, and never when Mattermost is itself framed by another site.
- Simulcast layer switching is not exposed. The player, and the Clips recorder, take whatever layer
  Broadcast Box sends; the plugin never calls Broadcast Box's `/api/layer`.
- **Clips' limits** — UDP to Broadcast Box, its LAN address, H.264 without B-frames, local file
  storage, Safari's silence, reconnects, very high bitrates, a slow disk, four streams at a time — are
  under [When clipping does not work](panel.md#when-clipping-does-not-work), and what a restart loses under
  [How long things are kept](panel.md#how-long-things-are-kept).
- **A stream's chat is hidden from everybody but a system admin with its id.** Its channel has no members
  and no team, so no list, search or right of Mattermost's leads to it, and the ids that clients get of its
  messages are not Mattermost's. Somebody who may act for the whole server and has the channel's id from the
  database can read it through the API while the stream is on, and other plugins are told of its messages.
  Whoever may watch a stream may read its chat without watching. It is removed from the database
  afterwards, not from backups made meanwhile nor from what other plugins or a database replica kept of it,
  and the removal waits while the plugin is off. On a server that searches with Elasticsearch or OpenSearch,
  the words stay in that index, where no search shows them: rebuild it with **Purge Indexes** to be rid of
  them. Copies of its pictures, while the plugin keeps any, go with the next daily look, as for every other
  message. A file that an admin put into it by other means goes with **Database cleanup**. While a chat is
  on, Mattermost's own integrity check names it as a channel without a team, which is meant. See
  [Chatting with a stream](panel.md#chatting-with-a-stream).
- **Shared clip and plan posts are guarded only while the plugin runs**; see
  [Security posture](#security-posture). The Mattermost mobile app shows a shared clip or plan as
  its message and link, and never shows that the clip has gone or the plan was cancelled; see
  [Sharing a clip](panel.md#sharing-a-clip) and [Sharing a plan](up-next.md#sharing-a-plan).
- **Push notifications go out only while Mattermost pushes, and are not kept.** Without
  Mattermost's own push notifications on, the plugin hears of nothing to push; a plugin that cancels
  a push before this one is asked stops it for Matty too; what was waiting to go, or to be tried
  again, is lost when the plugin stops or restarts; and in a cluster the limits are each node's.
  Calls' pushes, and other plugins', are not sent. See
  [When pushes do not arrive](push.md#when-pushes-do-not-arrive).
- **The soundboard has not yet met a real Mumble server.** It is built on what Mumble's own source
  says and tested against a stand-in; each server's version, permissions and bandwidth limit
  decide whether sounds are heard. Adding a sound needs a browser that encodes Opus at a constant
  bitrate (not Firefox on Android); playing one works anywhere. One Mattermost server only: in a
  cluster, a press reaching a node without the Mumble connection is refused. A Murmur that has fallen
  back to CELT drops the sounds. See [Setting the soundboard up](voice.md#setting-the-soundboard-up).
- **Talking from Matty has met no real phone on a real network here.** It is built on what WebRTC
  and Mumble's own sources say and tested with a WebRTC peer standing in for the phone against a
  stand-in Mumble server. One Mattermost server only: in a cluster it stays off. Four voices at
  once reach a phone; a phone behind a network that blocks UDP talks only with **Also take voice
  over TCP** on, and one that allows neither the voice port's UDP nor its TCP cannot talk, since
  there is no TURN. See [Talking from Matty](voice.md#talking-from-matty).
- **A tile left open earns hours**, for biggest fans and the 24/7 channel achievements as for Top
  Snoopers; the panel disconnects tiles nobody can see after a minute.
- **Live viewers may lose the sound after an OBS reconnect.** Found while Clips was designed: after a
  publisher reconnects, Broadcast Box v2.0.2 goes on sending the sound under the same identity with
  the new publisher's sequence numbers, and a receiver can drop those packets as repeats. The
  recorder notices its sound stop and reconnects; a viewer's tile may stay silent until it is tuned
  in again. It is Broadcast Box's to fix, and worth reporting there.
- **Broadcast Box can authorize playback and publishing externally.** Setting `WEBHOOK_URL` makes
  it POST `{action, ip, bearerToken, queryParams, userAgent}` to that URL on every WHEP and WHIP
  connect; a non-200 reply rejects the connection with 401, and a 200 reply returns
  `{"streamKey": "…"}` which *replaces* the presented token. The lock gates playback through the
  plugin; this hook would let Broadcast Box itself refuse anybody who reached it directly with a
  stream key, and let streamers publish with a long random secret that maps to a short stream key.
  The plugin does not implement it yet.
- **Stream keys never reach the browser** of anybody who isn't a system admin, but for their own. The panel addresses a stream by an opaque handle — an
  HMAC of the key under a per-installation secret — and the plugin maps it back server-side when it
  relays the WHEP offer. Only keys that are live right now resolve, so the relay cannot be used to
  probe for keys that are not already being served, and only an offer that Broadcast Box can answer
  with both the sound and the picture is passed on (the `POST /whep` row in
  [the contract](../contract/README.md) says which those are). From 3.0.0 the answer it relays back no
  longer carries the key (see [Upgrading to 3.0.0](upgrading.md#upgrading-to-300)). The bearer token you paste
  to unlock or link is masked
  behind a **Show** button (on the lock, the eye, **Show token**) that re-hides it after 15 seconds, so sharing your screen after peeking
  at it does not put it on display; your own stream key, which is public anyway, appears only in the
  link key's tooltip and the Relink sheet.
- **Bearer tokens the plugin makes** exist only once an admin has entered Broadcast Box's admin token; until
  then the plugin calls nothing under its `/api/admin`. That token can read every bearer token on Broadcast Box
  and delete every stream, so it is a secret setting: never in a log, a browser or a settings backup without
  passwords, sent to the **Broadcast Box URL** alone, and never along a redirect. With it the plugin
  reads the list of all profiles, everybody's bearer token included, and keeps none but those of the streams it
  made, and of the ones an admin had it take over. It makes and replaces only those, hides them with their own
  token, and removes none. A stream set up by hand is taken over only with the token its owner linked, so one that
  has gone to somebody else since is not handed back. Somebody's own token goes to that person alone, in answer to a
  `POST` from a session of their own, never to an integration or a personal access token, and never in `/me`. An
  admin can replace one from here, and is not shown it. It is worth as much as a password for their stream. So it is
  replaced within a minute of
  their Mattermost password being reset or changed, however that was done, and when their account is deactivated,
  made a guest or unlinked by an admin: somebody who got into an account can't go on streaming as its owner. A
  password that is kept elsewhere (LDAP, SAML, GitLab or the like) is not seen to change. Where Mattermost does not
  end sessions with a new password (`TerminateSessionsOnPasswordChange`), one from before it is not shown the
  token. A stream that is running already goes on until it stops, and until then the new token can't start one:
  Broadcast Box has no way to end it but a restart, which ends every stream. A token made for
  one person can't be linked by another. See [Set up streaming](unlocking.md#set-up-streaming).
- **A reserved profile's publish credential is the token, not the key.** Broadcast Box stores a
  profile as a file named `<streamKey>_<token>`, and `getProfileFileNameByBearerToken` matches only
  the token half — a UUID the streamer holds. Knowing someone's *key* does not let you publish as
  them. This is why linking asks for the bearer token rather than the stream name: holding the
  token is the proof of ownership, so nobody can claim a stream by typing its name. Note the
  distinction only holds for reserved profiles; under the default `STREAM_PROFILE_POLICY` of
  `ANYONE_WITH_RESERVED`, an *unreserved* key can still be published to by anyone who knows it.
  Set **Stream names** for every key so friendly names, not keys, appear as card titles.

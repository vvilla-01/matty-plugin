# The Matty Plugin client contract

What a client of Matty Plugin (id `ceo.villa.matty`) can rely on: the routes, the
events and the documents it reads. Three clients exist: the web panel in this repository (`webapp/`),
and in repositories of their own Matty, the native Android app, and Matty Plasma, the app for Fedora.
The panel ships inside the plugin and is always in step. The two apps are released on their own
schedules, so they and the plugin are written to this contract and released together.

- `contract.json`: which contract this is (`revision`) and the first version of the plugin that
  spoke it (`since`). The server says both in `GET /api/v1/access` and `GET /api/v1/me`
  (`contract`, `version`).
- `fixtures/`: what the server really answers, written by its own tests
  (`server/contract_test.go`) from the handlers and structs that serve a real client, and held to
  them byte for byte afterwards.

The revision is **4**, first spoken by **4.0.0**. 3 was 3.6.0 to 3.8.0, when the plugin was
VillaNET, `ceo.villa.villanet`; 2 was 3.5.0.

### What changed in revision 4

1. **The id.** Every route is under `/plugins/ceo.villa.matty/`, and the events are
   `custom_ceo.villa.matty_streams`, `_me`, `_accounts` and `_sound`. A client written for revision
   3 reaches and hears nothing of 4.0.0. Share links posted from 4.0.0 are
   `<Site URL>/plug/ceo.villa.matty/clip/<id>` and `.../plan/<id>`; links posted before it name
   `ceo.villa.villanet` and stand for the same clips and plans.
2. **The server's name and artwork.** `GET /access`, `GET /me` and the `me` event carry `name`, what
   this server calls the plugin (never empty: "Matty" unless an admin named it), and `artwork`,
   `{"emblem": bool, "ghost": bool}`: whether there is an emblem and a No Signal ghost to show. The
   icon always exists. `<plugin>/static/brand/logo` and `/ghost` answer `404` while there is none.
3. **`X-VillaNET-Peek` is `X-Matty-Peek`** (the web panel's preview sessions).
4. **`people[id].activity.source` is `"panel"`** where it was `"villanet"`: the title somebody named
   in What's on?.
5. **The stream id written into WHEP answers is `stream`** (it was `villanet`; nothing reads it).
6. Refusal sentences name the server's name for the plugin, `name`: "Matty is locked. Unlock it
   with your bearer token." (`fixtures/refusal-locked.json`) is "Acme TV is locked. …" on a server
   named Acme TV. They are shown as sent, as before. The messages of shared clip and plan posts
   name it too ("🎬 Matty clip · 0:45", "📅 Matty plan"); posts made before keep the words they had.
7. **Files a person saves**: settings backups are of kind `matty-settings` (a restore still takes
   `villanet-tv-settings`), saved as `matty-settings.json` or `matty-settings-with-passwords.json`;
   the airtime export is `matty-airtime.json`; clips and drafts are `clip-<id>.mp4` and
   `draft-<id>.mp4`; a downloaded clip of a streamer with no name is named after the server's name.
8. **`bannerColor` in `GET /me` may be empty**: no colour chosen, and a client then uses its theme's
   accent.

Nothing else moved: every other route's shape and every other field are as in revision 3. Two things
were added, each with a section of its own below: [a signed release](#a-signed-release) and
[the app check](#the-app-check). From 4.1.0, a third: [push notifications](#push-notifications).
From 4.3.0, a fourth: the voice server's channels and more about each person, and talking in them
from Matty, in [voice](#voice). From 4.4.0, a fifth: a newer release of the plugin, for system
admins, in [plugin updates](#plugin-updates); and a sixth: the oldest Matty a server answers, in
[a minimum Matty](#a-minimum-matty). From 4.6.0, when somebody was last on (`GET /people/seen`,
and `lastSeen` in `GET /access`) and Twitch's player inside Matty (`POST /twitch/watch` and the
page it opens), each a row in the tables below. The clip download's three routes, there since
3.2.1, are listed there too. From 4.7.0, the three most upvoted clips can be kept past the
retention: `top` on a kept clip and on its card, `expiresAt` `0` for it, and
`snapshot.clips.keepTop`, in the rows for `GET /clips` and `GET /clips/cards`
(`fixtures/clip-top.json`, `fixtures/clip-top-cards.json`). From 4.8.0, these additions. Members
let in by **Let everybody in**: `everybody` and `can` on `GET /access` and `GET /me`, with `access`
still `letIn`, where `can` names what such a member may do besides watching (`vote`, `join` and
`awards`, and a client ignores a word it does not know), and the routes that take them, in the rows
for those routes. `whip`, the address streaming software publishes to, on the same two routes.
Voice over TCP (`voice.tcp` on `GET /access`), the phone's `{"type": "bye"}`, and a join whose move
the voice server does not answer refused with `503` and `retryAfterMs`, in [voice](#voice). Levels
for chatting: `snapshot.levels`, `GET /levels`, `GET /levels/person`, the Chat board in
`GET /boards` and the bot's level-up message, in [levels](#levels). Profile looks, the colours
people choose for their names and a picture behind them: `snapshot.looks` (with `pictures` while
pictures behind names are on as well), `GET /looks`, the `/me/look` routes, `GET /look/picture` and
`DELETE /admin/look`, in [profile looks](#profile-looks). From 4.10.0, `GET` and
`PUT /admin/settings/form`, in [the settings page](#the-settings-page). From 4.11.0, these.
`GET /me?key=no`, the reader's own document without their stream key, in
[the reader's own document](#the-readers-own-document). `POST /twitch/app-connect` and
`POST /twitch/app-finish`, with which Matty connects Twitch in a sign-in window of its own, in
[connecting Twitch](#connecting-twitch). From 4.12.0, copies of the pictures people post from other
sites: `pictures` in `GET /access` and `GET /picture`, in
[pictures from other sites](#pictures-from-other-sites). From 4.14.0, `twitch` in `GET /accounts`:
who has connected which Twitch channel, in [what somebody is doing](#what-somebody-is-doing). A
button in the settings that tries the ones beside it out: the `type` `test`, in
[the settings page](#the-settings-page). When people are free, and when everybody is:
`snapshot.freeTimes`, `GET`, `PUT` and `DELETE /me/hours` and `GET /free-times`, in
[work hours and free times](#work-hours-and-free-times). And the GIF picker through this server:
`gifSearch` in `GET /access` and `GET /me`, and the `/gifs/` routes, in [the GIF picker](#the-gif-picker).
From 4.15.0, bearer tokens this server makes: `publishKey` in `GET /access` and `GET /me`, the
`/me/publish-key` routes, `not_yours` from `POST /me/link`, more in the answer of
`POST /admin/unlink`, and `/admin/publish-keys`, in [setting up streaming](#setting-up-streaming).
And `POST /whep` refuses an offer with a data channel in it.
From 4.16.0, everybody's streams for the admins: `people` in `GET /admin/publish-keys`, and
`POST /admin/publish-keys/take-over` and `/reset`, in [who may watch](#who-may-watch). And
connecting Twitch, Steam and Hytale in the person's own browser: `returnTo` in the three
`app-connect` routes, in [connecting Twitch](#connecting-twitch).
From 4.17.0, the chat of a stream: `chat` on a stream in the snapshot, `streamChat` in `GET /me`, the
`/stream-chat` routes, `PUT /me/stream-chat` and the event `stream_chat`, in
[chatting with a stream](#chatting-with-a-stream).
From 4.18.0, the messages of a 24/7 channel's chat can be deleted one by one, 24 hours after they were sent, while
the chat goes on: `lasts` in `GET /stream-chat`, in the same place. And three families of achievements,
`steam`, `twitch` and `hytale`, with the unit `account`, in [awards and the boards](#awards-and-the-boards).

These were there before 4.10.0, and are written down here for the clients that now use them: making
[clips](#clips) and the ends of streams still held, [the soundboard](#the-soundboard), looking
[titles](#titles-of-games-movies-and-shows) up, choosing awards, the rest of `GET /me`, and most of
the routes [for system admins](#for-system-admins). None of them has changed.

**Historical identifiers.** Some names were chosen when the plugin was VillaNET and stay as they are,
because they are stored in posts and data that already exist and nobody is shown them: the post
types `custom_villanet_clip`, `custom_villanet_clip_copy`, `custom_villanet_plan` and
`custom_villanet_plan_copy`, and the post props beginning `villanet_` (`villanet_clip_id`,
`villanet_plan_id`, `villanet_share_nonce` and their kin). A client draws cards by them exactly as
before.

Revision 3 changed two things from 2: three events, `access`, `twitch_link` and `account_link`,
became one, `me`; and the boards, the medals, the fans, the achievements and everybody's choice of
awards left the snapshot, which carries what was decided from them instead (see "Awards and the
boards").

## Keeping the two in step

1. Change the server.
2. Write the fixtures afresh and read the difference like any other:
   `VILLANET_UPDATE_GOLDEN=1 go test ./server/ -run TestContract`
3. In Matty: `tools/sync-villanet-contract.sh`, then make its tests pass. Its `VillaNetContractTest`
   decodes every fixture with the models the app uses and fails while its copies differ from
   these; while something the app holds that the server did not send is not empty (a default that
   assumes what the server never said); and while the server sends a field the app neither reads
   nor lists, with a reason, as not read.

**Raise `contractRevision`** (and `contractSince`, in `server/plugin.go`) when a client written for
the current revision would misread the new answers: a field removed, renamed, retyped or given
another meaning, a route or an event removed. **Never for an addition.** A client compares the
number for order: an app meeting an older contract asks nothing of that plugin and says which
version of the plugin it needs; an app meeting a newer one shows what it can read and says the app is the older
of the two. So raising the number puts every installed app out of step until it is updated.

No fixture holds a secret (no bearer token but the made-up one in `fixtures/publish-key-shown.json`, no
provider key, and a stream key only in the caller's own answers and in the admins' list of streams,
`fixtures/admin-publish-keys.json`), and no snapshot or event fixture holds anything of Steam or Hytale: the test that
writes them checks.

## What a client reads

Base: `<Site URL>/plugins/ceo.villa.matty/api/v1`. Every request the client itself decides to
make carries `Authorization: Bearer <session token>` and `X-Requested-With: XMLHttpRequest`.

From 4.18.0, the long lists (`GET /streams`, `/boards`, `/banners`, `/looks`,
`/levels`, `/accounts`, `/stream-chat`, `/clips` and `/clips/cards`) come packed with gzip, from
1,400 bytes, to a client whose `Accept-Encoding` names it. Browsers, OkHttp and Qt ask for that and
unpack it by themselves; a client that sets the header itself unpacks it itself. The `ETag` is the
same either way (`Vary: Accept-Encoding`), and so is a `304`. Nothing else is packed.

| Read | For | Notes |
| --- | --- | --- |
| `GET /access` | anybody signed in | `{access, configured, contract, version, name, artwork, release, app}`. The one read about the reader every screen needs, and the one a player repeats while it plays. `name` is what to call the plugin wherever a person reads it; `artwork` says whether to draw an emblem and a ghost; `release` is `{state, version}`, whether this plugin is a signed release (see "A signed release"); `app` is what the app check is set to and found for this session (see "The app check"), and from 4.4.0 `app.minimum` names the oldest Matty this server answers (see "A minimum Matty"); from 4.1.0, `push` says whether this server takes push registrations, with the key to register with (see "Push notifications"); from 4.3.0, while voice is on, `voice` says whether a Matty may talk in its channels (see "Voice"); from 4.4.0, for system admins only, `update` names a newer release of the plugin and says whether it can be installed from here (see "Plugin updates"); from 4.6.0, `lastSeen: true` while **Show when people were last on** is on and the reader is not a guest, and nothing otherwise (`fixtures/access-last-seen.json`): only then does `GET /people/seen` answer them; from 4.8.0, `everybody: true` and `can: ["vote", "join", "awards"]` for a reader let in by **Let everybody in** (every active account that is neither a guest nor a bot, while an admin has it on), whose `access` is still `letIn`: such a member may watch, upvote clips (`vote`), join plans (`join`) and see and choose their own awards and achievements (`awards`: `GET /awards/mine`, `GET /achievements/mine` and `POST /awards/display`), and nothing else that is for linked people; both are absent for everybody else (`fixtures/access-everybody.json`), and a client ignores a word in `can` it does not know; and from 4.8.0, `whip`, the address streaming software publishes to (WHIP, an https address), for a reader who is `linked` or `letIn` while an admin has set one, never for a locked one (`fixtures/access-whip.json`); and from 4.12.0, `pictures` while this server keeps copies of pictures from other sites (`fixtures/access-pictures.json`, see "Pictures from other sites"); and from 4.14.0, `gifSearch: true` while the GIF picker asks this server (`fixtures/access-gif-search.json`, see "The GIF picker"); and from 4.15.0, `publishKey` for a reader who may have this server make them a bearer token, or whose token it made (`fixtures/access-can-set-up.json`, `fixtures/access-set-up.json`, `fixtures/access-token-replaced.json`, see "Setting up streaming"). `access` is `linked`, `letIn`, `locked` or `unknown` (the store did not answer: take nothing away, ask again). |
| `GET /release` | anybody signed in | `{state, version, reason?, manifest?, rsa?, mldsa87?}`: whether this plugin is a signed release, and the release's manifest and both signatures for a client to verify for itself. See "A signed release". |
| `POST /app/challenge` | anybody signed in, 10 a minute | `{challenge, expires}`: a challenge for this session's app check, good for five minutes and for one answer. See "The app check". |
| `POST /app/attest` `{challenge, origin, chain, claims}` | anybody signed in, 10 a minute | `{state, reason?, development?, versionCode?, expires}`: the verdict for this session. See "The app check". |
| `GET /streams` | anybody signed in | The snapshot. Answers with an `ETag`; sent back as `If-None-Match` it answers `304` when nothing a person could see has changed. |
| `GET /boards` | anybody signed in | The boards and everybody's record (below). `ETag` and `304` as above, and `304` to any tagged read before the server has published anything since it started. Read when somebody looks at a board or a profile, each minute while a board stays open, and when `snapshot.boards.version` moves (see "When to read it"); never on a timer of its own otherwise. |
| `GET /banners` | anybody signed in | Everybody's profile banner (below). `ETag` and `304` as above. Read when a profile is opened and `snapshot.banners.version` is not the `version` of the copy in hand. |
| `POST /me/banner` | anybody signed in who is a regular member (not a guest, not a bot), 6 in 10 minutes | The picture as the body, `Content-Type` `image/jpeg`, `image/png` or `image/gif`, and `image/webp` where the server [takes it](#pictures); from 3.8.0 `?crop=x,y,w,h` may say the part to show. `201 {v, type, crop?}`. |
| `PUT /me/banner/crop` | the same, 30 in 10 minutes, from 3.8.0 | `{"crop": [x, y, w, h]}` or `{"crop": null}`, and `"v"` may name the picture it was chosen for: the part of the banner one has now that shows. `200 {v, type, crop?}`; `409 conflict` when the banner is another picture now. |
| `DELETE /me/banner` | anybody signed in, never metered | `{ok: true}`, also when there was none. |
| `DELETE /admin/banner?user=` | a system admin, whatever the lock | `{ok: true}`, also when there was none. |
| `GET /looks` | anybody signed in, from 4.8.0 | Everybody's profile look (see "Profile looks", `fixtures/looks.json`). `ETag` and `304` as above. `409 conflict` "Profile looks are off on this server." while they are off. |
| `PUT /me/look` | anybody signed in who is a regular member, 30 in 10 minutes, from 4.8.0 | `{"name"?, "background"?, "accent"?}`, each `"#rrggbb"` or `null`: the reader's own colours set or cleared, the others kept. `200`, the look as one `people` entry (`fixtures/look-saved.json`; `fixtures/look-moved.json` with a background that had to be moved). |
| `DELETE /me/look` | anybody signed in, never metered, from 4.8.0 | `{ok: true}`, also when there was none, and also while looks are off. |
| `POST /me/look/picture` | anybody signed in who is a regular member, 6 in 10 minutes, from 4.8.0 | The picture behind the reader's name as the body, `image/jpeg` or `image/gif`, and `image/webp` where the server [takes it](#pictures); a GIF with `?crop=`. `201 {v, type, crop?}`, `type` as it was sent. |
| `PUT /me/look/picture/crop` | the same, 30 in 10 minutes, from 4.8.0 | As `PUT /me/banner/crop`, for the picture behind the reader's name. |
| `DELETE /me/look/picture` | anybody signed in, never metered, from 4.8.0 | `{ok: true}`, also when there was none, and also while pictures are off. |
| `DELETE /admin/look?user=` | a system admin, whatever the lock and the settings, from 4.8.0 | Somebody's colours and picture taken away. `{ok: true}`, also when there were none. |
| `GET` and `PUT /admin/settings/form` | a system admin, whatever the lock, from 4.10.0 | The plugin's settings, to show and to change. See [the settings page](#the-settings-page). |
| The other `/admin/` routes | a system admin, whatever the lock | Who may watch, chat levels, clips, announcements, history cleanup, database cleanup, inactive accounts, notices to ntfy, preview pictures, sounds and connected accounts. See [for system admins](#for-system-admins). |
| `GET /people/seen?id=` | anybody signed in who is not a guest, from 4.6.0 | `{id, seen}` (`fixtures/people-seen.json`): when the person with that Mattermost user id was last connected to Mattermost, from any app, in Unix milliseconds rounded down to the minute; `0` when they have not been seen since the setting, or **Deactivate inactive accounts**, was turned on, and always for a bot, a deactivated account or an id nobody has. Somebody connected now is seen now: a connection counts from when it is signed in, whether it signed in as it opened or just after, until it closes. It counts from when either was turned on, or the plugin started: somebody already connected then is noted at their next connection, post, or request to the plugin. It is the newer of what the answering node holds and what the store kept, which every node writes at most every five minutes a person, so another node's time may be up to five minutes behind. `Cache-Control: no-store`. `409 conflict` "Last seen is off on this server." while **Show when people were last on** is off (`/access` then has no `lastSeen`); `400 bad_request` for an `id` that is not a Mattermost user id; `403 forbidden` to a guest; `503 store` when Mattermost did not answer. Refused like any route by `app_outdated` and `app_unverified`. |
| `GET /levels` | anybody signed in, from 4.8.0 | `{version, people}` (`fixtures/levels.json`): `people` is everybody with any XP whose account is not deactivated, by Mattermost user id, with their level, `0` included. Read when `snapshot.levels.version` is not the `version` of the copy in hand; `ETag` is the version, and `If-None-Match` with it answers `304` with no body. `Cache-Control: private, no-cache`. `409 off` "Levels are off on this server." while levels are off (`fixtures/refusal-levels-off.json`; the snapshot then has no `levels`); `503 store` when the levels could not be read. See [levels](#levels). |
| `GET /levels/person?id=` | anybody signed in, from 4.8.0 | `{level, xp, levelXP, nextXP, rank, messages}` (`fixtures/levels-person.json`): what a rank card shows for the person with that Mattermost user id. `xp` is all their XP, `levelXP` the XP inside their level and `nextXP` what the whole level takes; `rank` is their place by XP among everybody `GET /levels` lists, from 1, and `0` for somebody it does not list; `messages` is how many of their messages earned. Somebody with no XP is `{0, 0, 0, 100, 0, 0}`, and so is somebody whose account is deactivated: their XP is kept, and their card comes back once the account is active again. `Cache-Control: no-store`. `409 off` while levels are off; `400 bad_request` for an `id` that is not a Mattermost user id; `503 store`. |
| `GET /accounts` | linked or let in | Everybody's Steam status and Hytale names, from 4.14.0 the Twitch channel each connected, and what each person is doing (below). `ETag` and `304` as above. Nothing in it moves by itself. |
| `POST /me/link {token}` | anybody signed in, 5 per 15 minutes | `{streamKey, access, configured}`: the caller's access after the link. An empty token is `400 bad_request`. |
| `DELETE /me/link` | anybody signed in, never metered | `{streamKey: "", access, configured}`: the caller's access after the unlink. |
| `POST /me/publish-key`, `/me/publish-key/show` and `/me/publish-key/new` | anybody signed in but guests and bots, with an interactive session; 10 in 10 minutes together; from 4.15.0 | A stream of the reader's own, made and linked in one press (`fixtures/publish-key-set-up.json`, as a link answers), its bearer token, and a new token in its place (both `fixtures/publish-key-shown.json`). See [setting up streaming](#setting-up-streaming). |
| `GET /me` | anybody signed in | The web panel's own document: the reader's stream key, connected accounts and panel settings, and `name`, `artwork`, `release` and `app` as on `/access`; for system admins, `releaseAlert` when the plugin's files are not as signed or its folder holds other files nobody signed, and from 4.1.0 `pushAlert`, a sentence, while push notifications are switched on here and Mattermost pushes to nobody (see "Push notifications"), and from 4.3.0 `voiceTalkAlert`, a sentence, while talking from Matty is switched on and its voice port is down (see "Talking from Matty"), and from 4.4.0 `updateAlert`, `{version, url}`, while a newer release of the plugin is known (see "Plugin updates"); from 4.8.0, `everybody`, `can` and `whip` as on `/access` (`fixtures/me-whip.json`). `bannerColor` is `""` when no colour is set: draw the banner in the theme's accent. From 4.11.0, `?key=no` leaves the stream key out (`fixtures/me-linked-no-key.json`). From 4.14.0, `gifSearch`, and from 4.15.0, `publishKey`, as on `/access`. From 4.17.0, `streamChat`, in [chatting with a stream](#chatting-with-a-stream). See [the reader's own document](#the-readers-own-document) for every field. |
| `POST /twitch/app-connect` `{}`, `POST /twitch/app-finish` `{query}` | linked, with an interactive session; connecting 5 in 15 minutes; from 4.11.0 | `{url, finishAt, expiresIn}` (`fixtures/twitch-app-connect.json`), and `{ok, account}` (`fixtures/twitch-app-finish.json`): connecting a Twitch channel in the client's own sign-in window, or from 4.16.0, with `{returnTo}`, in the person's own browser (`fixtures/twitch-app-connect-browser.json`). See [connecting Twitch](#connecting-twitch). |
| `DELETE /twitch/link`, `POST /twitch/notice` | anybody signed in, never metered | `{ok: true}`: Twitch disconnected; and the notice that somebody else proved the reader's channel, read. |
| `GET /awards/mine` | linked; from 4.8.0 also a member let in by Let everybody in | `{show, readable, held}` (`fixtures/awards-mine.json`, `fixtures/awards-mine-automatic.json`): the reader's own awards, and which of them they chose. See [awards and the boards](#awards-and-the-boards). |
| `POST /awards/display` `{show}`, `DELETE /awards/display` | the same, 10 a minute; the `DELETE` for anybody signed in | `{ok, show}`: which awards show beside the reader's name. The `DELETE` goes back to Automatic. |
| `POST /media/search` `{kind, q}` | linked, 40 a minute | `{results, unavailable?, incomplete?}`: titles to pick from. See [titles of games, movies and shows](#titles-of-games-movies-and-shows). |
| `GET /clips` | linked or let in | `{clips: [...]}`, newest first: each clip as `fixtures/clip.json`. `snapshot.clips.version` changes whenever a clip, a title, a picture, a count or when a clip goes does: a client keeps the list it has until that moves. From 4.7.0, while **Keep the 3 most upvoted clips** is on, `snapshot.clips.keepTop` is `true`, and absent otherwise. Each clip the server keeps then carries `top`, its rank from 1 to 3 by upvotes, and `expiresAt` `0`: it does not go by age while it stays among the three (`fixtures/clip-top.json`). `top` is absent on every other clip and while the setting is off. A clip that leaves the three goes 24 hours later or at its usual time, whichever comes last, and its `expiresAt` says when. The version moves when the ranking does. |
| `GET /clips/clip?id=` | linked or let in | One clip. `410 clip_gone` once it has expired or been deleted, which is the only answer that means so. |
| `GET /clips/cards?ids=` | linked or let in | Up to 25 ids, comma separated: `{cards: {id: card or null}}`, `null` for a clip that has gone. A card says when its clip goes (`expiresAt`). From 4.7.0 a kept clip's card has `expiresAt` `0` and its `top`, as in the list (`fixtures/clip-top-cards.json`). |
| `POST /clips/vote?id=` `{up}` | linked; from 4.8.0 also a member let in by Let everybody in | `{upvotes, voted}`. A member's upvote counts as a linked person's while the setting is on, and stops counting when it goes off. |
| `GET` and `POST /clips/drafts`, `DELETE /clips/draft`, `PUT /clips/draft/thumb`, `POST /clips/draft/publish` | linked | Making a clip (`fixtures/clip-draft.json`, `fixtures/clip-drafts.json`). See [clips](#clips). |
| `DELETE /clips/clip?id=`, `POST /clips/report?id=`, `PUT /clips/picture?id=`, `PUT /clips/streamer`, `POST /clips/wipe?handle=` | linked | Taking a clip down, reporting it, giving it a picture, and a streamer's say over clips of their stream. See [clips](#clips). |
| `POST /clips/download-ticket` `{id}` | linked, while the clip says `canDownload`; 10 in 10 minutes | `{url}` (`fixtures/clip-download-ticket.json`): `url` is a path from the plugin root, `/plugins/ceo.villa.matty/api/v1/clips/download?t=<ticket>`, without the Site URL's subpath; a client takes the ticket from it and asks `<its server's base>/plugins/ceo.villa.matty/api/v1/clips/download?t=<ticket>`. The ticket is for this person and this clip, good for 60 seconds and once; a newer one replaces it. Refused with the clip routes' `{error, code}`: `403 downloads_off` (the admin's switch), `403 streamer_downloads_off` (the streamer turned downloads of their clips off), `403 locked` and `403 watch_only` (not linked), `410 clip_gone`, `400 bad_request`, `429 rate_limited` with `retryAfterMs`, `503 storage_unavailable` and `503 store`. Since 3.2.1. |
| `GET /clips/download?t=` | linked, with the session (the same `Authorization` as every request) | Spends the ticket and answers `303 See Other` with `Location: download?d=<address>`, relative to the path of the request it answers (so resolved against that request's URL it is the same route with `?d=`). Never cached. A ticket that is not this person's, spent, older than 60 seconds or for a clip that may no longer be downloaded is a `text/plain` sentence to show as it is (`410`, `403`, `503`), never JSON. Since 3.2.1. |
| `GET /clips/download?d=` | linked, with the session, for the person the address was made for | The clip: `200 video/mp4`, ranges too (`206`), with `Content-Disposition: attachment` naming the file ("<Streamer> - <title> - <YYYY-MM-DD HHMM>.mp4", in the reader's time zone; sanitise it before using it as a file name). The address is signed for that person, works on any node and lasts ten minutes, for any number of requests. Every rule is checked again on each; a refusal is a `text/plain` sentence (`410`, `403`, `404`, `503`). Since 3.2.1. |
| `POST /clips/share?id=` `{channelId}`, `POST /schedule/share` `{id, channelId}` | linked | `201 {postId, channelId}` for a new post; `200` with the earlier post for the same share made in the last minute. |
| `GET /sounds`, `POST /sounds`, `POST /sounds/play`, `/edit`, `/remove` and `/remove-mine`, `GET /sounds/audio` | linked; removing one's own for anybody signed in | The soundboard (`fixtures/sounds.json`). See [the soundboard](#the-soundboard). |
| `POST /schedule/join` `{id, join}` | joining: linked, and from 4.8.0 a member let in by Let everybody in; leaving: anybody signed in | `{ok: true}`. The plan in the snapshot says whether there is room (`full`). |
| `GET /me/hours`, `DELETE /me/hours` | anybody signed in, never metered, from 4.14.0 | `{set, zone?, shifts, off, savedAt?}` (`fixtures/hours.json`, `fixtures/hours-none.json`): when the reader is not free, their own and nobody else's. The `DELETE` removes them, and answers `{ok: true}`, also when there were none. See [work hours and free times](#work-hours-and-free-times). |
| `PUT /me/hours` `{zone, shifts, off}` | linked, or a member let in by Let everybody in; 30 in 10 minutes; from 4.14.0 | When the reader is not free, all of it, in place of what there was. Answers as the `GET`. |
| `GET /free-times?zone=&at=&plan=` | the same, 60 a minute, from 4.14.0 | `{people, days, pick?, asked?}` (`fixtures/free-times.json`): the best time to start on each of the next fourteen days, and what `at` means for everybody. `Cache-Control: no-store`. |
| `POST /whep` | linked or let in | The WebRTC offer as the body (`application/sdp`), the stream's handle in `X-Stream-Handle`; the answer is the SDP. The offer is read as Broadcast Box's own WebRTC library reads it, and must have exactly one audio and exactly one video section (a section turned down at port 0 counts, and is refused), each offered (a port other than 0, or port 0 with `a=bundle-only`) and each with its own first direction attribute `recvonly` or `sendrecv` (a section with none of its own is refused, whatever the session says). Each of the two must also hold at least one format Broadcast Box plays, by name, clock rate and channels (sound: Opus; picture: H.264, H.265, VP9 or AV1; profiles, the order and whatever else is offered don't matter, and a format that only repairs another, with an `apt`, is not one), and be named (`a=mid`) in the offer's first group (`a=group:BUNDLE`) under a name no other section has. Browsers write the names and the group by themselves; another WebRTC library may need its bundle policy set (`max-bundle`). Nothing else may be in the offer: from 4.15.0 one with a data channel, or any other section, is refused, as Broadcast Box can't answer it. A request with no handle or no body at all is `400 bad_request`. Any other offer, one that does not parse, one with a carriage return that does not end a line, and a body over 64 KiB, is `400 bad_offer` and is never passed on to Broadcast Box. |
| `GET`, `POST`, `PUT` and `DELETE /stream-chat`, `POST /stream-chat/reaction` | linked or let in, from 4.17.0 | The chat of a stream: read, write, change, delete and react. See [chatting with a stream](#chatting-with-a-stream). |
| `PUT /me/stream-chat` `{on}` | linked, 20 a minute, from 4.17.0 | Whether the chat shows with the caller's own streams. `{on}`. |
| `POST /twitch/watch` `{login}` | linked or let in, 30 a minute, from 4.6.0 | A Twitch live in the snapshot (`source: "twitch"`, its `twitchLogin`), opened in Twitch's own player inside the client, while the snapshot says `twitchEmbed`. `{url, parent}` (`fixtures/twitch-watch.json`): `url` is a path from the plugin root, `/plugins/ceo.villa.matty/api/v1/twitch/player?t=<ticket>`, without the Site URL's subpath, which a client appends to its own server's base (the address before `/plugins`), as for the clip download ticket; `parent` is the host the page names to Twitch's player, the Site URL's host. Twitch plays only when that is the host of the page that frames it, so a client uses the page only when `parent` is the host of its own server's base, and otherwise opens `https://www.twitch.tv/<login>` outside. `Cache-Control: no-store`. `409 conflict` with the reason as a sentence while **Play Twitch streams inside Matty** is off, or while Twitch's player cannot run on pages at the Site URL (not `https`, a port other than 443, an IP address; `localhost` is fine); `400 bad_request` for a `login` that is not `^[a-z0-9_]{1,25}$`; `404 not_found` "This server does not follow that Twitch channel." for a channel nobody here connected; `429 rate_limited` with `retryAfterMs`; `503 store`. |

Events (names after `custom_ceo.villa.matty_`):

| Event | To | Carries | Do |
| --- | --- | --- | --- |
| `streams` | everybody | `payload`: the snapshot as a JSON string; `tag`: its tag, bare (the `ETag` of `GET /streams` is the same tag in quotes) | Show it. Keep the tag for the next conditional read. |
| `me` | one person, or everybody | `name` and `artwork`, as `GET /access` gives them; nothing about anybody | What the server holds about the reader may have changed: their access (a link, an unlink, a let-in), or one of their own connections (Twitch, Steam, Hytale); or, sent to everybody, the server's name for the plugin or its artwork, or the app check's setting or what it accepts (the certificates, the boot keys, the Site URL; a Matty then proves itself again if its verdict no longer counts), or, from 4.4.0, the oldest Matty this server answers, or, from 4.12.0, whether there are copies of pictures and for which sites, or, from 4.14.0, whether the GIF picker asks this server. Ask again: `GET /access`, and for a client that shows connections, `GET /me`. It never says what changed, so it can never be what unlocks anybody. |
| `accounts` | everybody | nothing | If the reader may watch, `GET /accounts` again. Sent at once for the first change of a quiet ten seconds, and at most once in any ten. |
| `sound` | each person in voice | `busyUntil`: when the next sound may start (Unix ms) | A soundboard greys its tiles until then. It names no sound and no person; a client with no soundboard ignores it. See [the soundboard](#the-soundboard). |
| `stream_chat` | whoever asked for that stream's chat in the last 90 seconds, from 4.17.0 | `handle`, `room`, and one of `post` (a message as a JSON string) and `deleted` (an `id`) | Put it into the chat in hand. See [chatting with a stream](#chatting-with-a-stream). |

Pictures and video are loaded, not asked for: a native client sends them the session token only,
to the signed-in server's exact origin, and never `X-Requested-With` (duty 1). `v` is a version from
the snapshot (`stillVersion`, `thumbnailVersion`, `pictureVersion`, `previewVersion`), from the
clip (its picture's) or from `GET /banners`, there only to tell a cached copy from a new one.

| Load | For | Notes |
| --- | --- | --- |
| `GET /stills?handle=&v=` | linked or let in, and system admins | A live card's preview picture. |
| `GET /channel/picture?handle=&v=`, `GET /channel/thumbnail?handle=&v=` | linked or let in | A 24/7 channel's picture and its thumbnail. |
| `GET /twitch/preview?handle=&v=` | linked or let in | A Twitch card's picture. |
| `GET /twitch/player?t=` | anybody holding the ticket from `POST /twitch/watch`, with no session, from 4.6.0 | A page on the server's own origin holding Twitch's player for that channel, full size on black, and nothing else: `<iframe src="https://player.twitch.tv/?channel=<login>&parent=<parent>&autoplay=true&muted=false" allow="autoplay">`, over the whole window (`position:fixed; inset:0`), whatever the height of the page's `html`. The page's one script sets its `<meta name="viewport">` from the window's size in CSS pixels at scale 1: it is laid out as wide as the window, or wider when the window is narrower than 400 or shorter than 300, and scaled down to fit, so the player is never smaller than 400 by 300 CSS pixels and never clipped, in either orientation; it does so at once and on every resize, which needs a WebView with the wide viewport on. A browser that ignores the viewport tag lays it out as wide as its window. The frame is allowed autoplay but not full screen, so Twitch's player cannot go full screen: a client that wants the player on the whole screen makes the page's window fill it. Headers: `Content-Security-Policy: default-src 'none'; frame-src https://player.twitch.tv; style-src 'unsafe-inline'; script-src 'sha256-<the script's hash>'; frame-ancestors 'none'`, `Referrer-Policy: strict-origin`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`. The ticket is signed by the server, works on any node and lasts two minutes, for any number of loads; each new player asks `POST /twitch/watch` again. An unknown or old ticket, the setting turned off, or a channel no longer followed: `404`, a `text/plain` sentence ("This Twitch player has expired. Close it and open the stream again."). `GET` only. |
| `GET /clips/thumb?id=&v=`, `GET /clips/video?id=` | linked or let in | A clip's picture, and its video (`HEAD` and ranges too). A clip with no `thumb` has no picture: show something else, such as a frame of its video. |
| `GET /clips/draft/video?id=` | the draft's owner | The video of one's own draft (`HEAD` and ranges too). See [clips](#clips). |
| `GET /media/image?ref=&size=` | anybody signed in | A title's art (`size` is `thumb`, `cover` or `backdrop`). |
| `GET /banner?user=&v=` | anybody signed in | Somebody's profile banner, `v` from `GET /banners`. Kept for a year: another picture is another `v`. |
| `GET /look/picture?user=&v=` | anybody signed in, from 4.8.0 | The picture behind somebody's name, `v` from `GET /looks`, as `GET /banner` is. `409 conflict` while pictures behind names are off. |
| `GET /picture?url=` | anybody signed in, from 4.12.0 | The server's copy of a picture from another site, fetched now if there is none yet: see [pictures from other sites](#pictures-from-other-sites). |
| `GET /gifs/trending`, `GET /gifs/search?q=`, `GET /gifs/picture?url=` | anybody signed in, from 4.14.0 | GIPHY's API and its previews through this server: see [the GIF picker](#the-gif-picker). |
| `<plugin>/static/brand/icon`, `<plugin>/static/brand/logo`, `<plugin>/static/brand/ghost` | anybody, no session needed | The icon (always there: Matty's own unless an admin uploaded another), and the emblem and the No Signal ghost, which exist only when `artwork.emblem` and `artwork.ghost` say so and answer `404` otherwise. |

## A signed release

An addition to revision 4: `release` in `GET /access` and `GET /me`, and `GET /release`. A client
that does not read them loses nothing.

A release of the plugin is signed with Matty's own two keys, the ones the app is signed with: RSA
4096 and ML-DSA-87. The bundle carries `release/manifest.txt` and, beside it, the two signatures
over its exact bytes. The plugin checks its own folder once when it starts, and says what it found:

- `signed`: both signatures verify against the two certificates built into the plugin, the
  manifest is for this version and this server's platform, every file it lists is on disk with its
  size and SHA-256, and it lists `plugin.json`, this platform's executable and the web panel's
  bundle. There is no `plugin.yml` or `plugin.yaml` (Mattermost reads either in place of
  `plugin.json`), and nothing it does not list is in the web panel's bundle's folder (Mattermost
  serves every file there) or in the `public` folder (Mattermost serves every file there to
  anybody). Other files on disk that it does not list are told to system admins and are no
  failure: Mattermost does not read them.
- `unsigned`: there is no `release` folder. Every development build is unsigned, and so is any
  build somebody makes of their own (`fixtures/release-unsigned.json`).
- `altered`: there is a `release` folder, and something about it, or about the files, is not as
  signed. `reason` says what.

It is evidence, not a lock: the plugin runs in every state, and a server program that was altered
can skip its own check. What it shows is which release a server presents, not what code it runs.

`GET /release` answers `{state, version}`, and, whenever there is a release folder, what is in it
as found: `manifest` (the text), `rsa` and `mldsa87` (each signature, base64). `reason` is there
when the state is `altered`. A client verifies for itself and never takes `state` for it:

1. Both signatures, over the bytes of `manifest` exactly as sent, before anything in it is read.
   `rsa` is RSASSA-PSS with SHA-512, MGF1 with SHA-512 and a 64-byte salt, 512 bytes (on Android,
   `SHA512withRSA/PSS`); `mldsa87` is pure ML-DSA-87 (FIPS 204) with the empty context, 4627 bytes
   (`ML-DSA-87`). Each is checked against a certificate the client holds itself, never one that
   travels: SHA-256 `E5:52:50:BE:A6:69:00:39:B7:84:9E:33:B0:49:08:8E:CB:B9:98:D9:F2:0A:AA:8C:7E:B2:DC:5A:43:63:27:3C`
   (RSA) and `75:78:CB:63:B4:3E:CC:6F:B1:27:64:51:54:F5:22:FB:15:D1:3A:26:08:E4:59:BC:F4:2A:7C:D1:41:86:A9:49`
   (ML-DSA-87). Either one failing or missing is a failure.
2. Then the manifest, strictly: printable ASCII and line feeds, ending in one, and in this order

       matty-release-manifest 1
       product ceo.villa.matty
       kind plugin
       version 4.0.0
       platform linux-amd64
       files 4
       <sha256> <size> assets/icon.svg
       ...

   `product` and `kind` exactly so, `version` the `version` the server reports, `platform` one or
   more platforms sorted and joined by commas, `files` the number of lines after it. Each line is
   a lower-case SHA-256, a size in bytes with no leading zero, and a path, sorted by byte value,
   each path once. The first line names the format and is what keeps these signatures from meaning
   anything else.

The SHA-256 of the manifest is the release's identity. `build/sign-release.sh` makes a signed
release and `build/checkrelease` checks one, with the plugin's own code.

## The app check

An addition to revision 4: `app` in `GET /access` and `GET /me`, `POST /app/challenge`, `POST
/app/attest`, and the refusal `app_unverified`. A client that does not read them loses nothing while
the server's setting is `off` or `report`.

Matty proves to the server, on Android's word rather than its own, that it is the official build: a
key made in the phone's Keystore with a challenge from the server, whose attestation says which app
asked for it, which certificate signed that app, and whether the phone's bootloader is locked and its
system verified. The verdict is the session's: another session of the same person, or the same
session after a new sign-in, proves itself again.

`app` is `{check, state, reason?, development?, versionCode?}`, and on a computer `desktop?`, `version?`
and `earn?` ([below](#on-a-computer)):

- `check` is the server's setting: `off` (nothing is checked, and the two routes answer `403`),
  `report` (the default: checked and shown) or `require` (a Matty that has not passed is refused).
- `state` is `verified`, `unverified` (checked and failed: `reason` says why, in the server's
  words) or `none` (never checked in this session, or the verdict has expired, or it was given for
  what the server no longer accepts, or `check` is `off`). A verdict of verified is held, each time
  it is read, to what it was given for: once its signing certificate or the phone's own boot key is
  taken off the admins' lists, or a plugin release carrying another copy of Google's revocation
  list is installed, it is `none`. A verdict of unverified counts only under the rules it was
  judged by: once what the server accepts changes in any way (a certificate or a boot key listed or
  taken off, another copy of the revocation list, the Site URL), it is `none`; the setting `check`
  is not one of those rules. Either kind of verdict that stops counting is `none` with the reason
  "This server's rules for the app check have changed, and this Matty is to be checked under the
  new ones." When the setting `check`, the certificates or boot keys it accepts, or the Site URL
  change, the server sends the `me` event to everybody; a Matty then asks `GET /access` again and
  proves itself if its verdict no longer counts.
  `reason` may also come with `none` when the server could not read its records just now, and,
  from 4.5.0, with `check` at `require` and a minimum in force (see "A minimum Matty"), to a client
  whose `User-Agent` says a version that meets the minimum while its session's pass was proved with
  an older version, or with none kept: then `state` is `none`, with no `versionCode`, and the
  reason is the refusal's sentence, so that the client proves itself again.
- `development`, with `verified`: only the development build of the plugin would pass it (an
  emulator, a debug build). A client says so beside the verdict.
- `versionCode` is the app's version code as Android attested it. A verdict lasts 30 days or until
  the session ends, whichever is sooner; a client proves itself again when `state` is `none` and
  `check` is not `off`, and when its own version code is not `versionCode`.

From 4.14.0 the proof of a build Matty itself signed also earns its person the achievement `android`
(see [Awards and the boards](#awards-and-the-boards)). A phone does nothing for it: it proves itself as
above, and a session that passed before the server had the achievement earns it when it next reads `app`.

Proving itself (`fixtures/app-challenge.json`, `app-attest-verified.json`,
`app-attest-unverified.json`, `access-app-verified.json`):

1. `POST /app/challenge` (no body) answers `{"challenge": "<base64 of 32 bytes>", "expires": <ms>}`.
   A session may hold three at once; a fourth replaces the oldest.
2. The attestation challenge is the SHA-256 of the UTF-8 text

       matty-app-check 1
       <origin>
       <user id>
       <challenge>

   lines joined by a single line feed, with none after the challenge, which is the base64 exactly as
   sent. `origin` is the address the client reaches the server at, as `scheme://host[:port]`: lower
   case, the port left out when it is the scheme's default (80, 443), no path, and the host as
   OkHttp's `HttpUrl.host` writes it: an IPv6 address in brackets in its shortest form (RFC 5952),
   one that maps an IPv4 address as that IPv4 address, and a name that is not ASCII in its `xn--`
   form (`https://bücher.example` is `https://xn--bcher-kva.example`). For `https://chat.example.com`, user `uid-alice` and challenge
   `AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=` it is
   `c398158673574461506bf44b65ed7a43ef8322a0804efb3b2ee73c94e475e6ab`.
3. The client generates an EC P-256 signing key in the Android Keystore with that as its attestation
   challenge (StrongBox where the phone has it), reads the key's certificate chain, deletes the key,
   and sends `POST /app/attest` with `{"challenge": "<as sent>", "origin": "<as in 2>", "chain":
   ["<base64 DER>", ...], "claims": {...}}`, the chain leaf first, as Keystore gives it. `claims` is
   what the app reads of itself (`package`, `versionCode`, `currentSigner`, `history`, `hybrid`):
   kept beside the verdict for admins as the app's own word, and never decided by.
4. The server spends the challenge (once, for this session, within its five minutes: otherwise `409
   conflict`, and the client asks for a new one), holds `origin` to its own Site URL's, derives the
   challenge again from its own origin and the session's user, and reads the chain. The answer is
   `200` with the verdict whether it passed or not: `{"state": "verified"|"unverified", "reason"?,
   "development"?, "versionCode"?, "expires": <ms>}`. A body that is not such a request is `400`.

What passes, in this order: the origin is the Site URL's; the chain ends in a root whose key is one
of Google's three hardware attestation roots (by its SubjectPublicKeyInfo SHA-256: `feb2ea75...fbae`
for the RSA root, every issue of it, `3ee44512...07ec` for the ECDSA one and `44868304...34c1` for the
ML-DSA one) and that signed itself; from that root down, every certificate is signed by the next, and every one that signs is
a certificate authority (but the attestation key's own on a factory-provisioned chain, which some
phones were given without the flag); and only the first certificate carries an attestation; no
certificate between the first and the root has expired (on a remotely provisioned chain) or is not
yet valid; none is on Google's list of revoked attestation certificates as the plugin carries it;
the attestation is a version the server reads (2, 3, 4, 100 to 500, and later hundreds); both
security levels are TrustedEnvironment or StrongBox; the challenge is the derived one; the key was
generated in the secure hardware; the secure hardware's root of trust says the bootloader is locked
and the boot state is Verified, or SelfSigned with a verified-boot key the server accepts
(GrapheneOS's, built in, and any an admin adds); the app is exactly one package, `ceo.villa.matty`,
signed with exactly one certificate, Matty's (`E5:52:50:BE:...:27:3C`, the RSA certificate: Android
attests the first certificate of an app's signing history, never the ML-DSA one) or one an admin
adds; and the key is not one every app may use.

With `require`, every request whose `User-Agent` begins `Matty/` and whose session has not passed is
refused on every route but `GET /access`, `GET /me`, `GET /release`, the two above,
`DELETE /me/push` (taking its own push registration back always works), from 4.3.0
`POST /voice/leave` (leaving voice always works) and, from 4.14.0, the `GET /gifs/` routes
(the GIF picker is chat's), with `403` and
`app_unverified` (`fixtures/refusal-app-unverified.json`); the sentence says why. Requests that
do not say they are Matty, the web panel's among them, are not refused by it. The check recognises
the official app; it cannot wall out a program that hides what it is.

From 4.9.0, an admin may have it refuse them as well: then every request, whatever its `User-Agent`,
is refused on the same routes until its session has passed, but for `/api/v1/admin/`, which asks for
a system admin itself.

### On a computer

From 4.9.0, for Matty Plasma, the Linux desktop app (`fixtures/access-app-desktop.json`,
`app-attest-desktop-verified.json`, `app-attest-desktop-unapproved.json`). A computer has no Android
to vouch for it, so it proves less, by the same two routes and with the same refusals.

`app.desktop` says which computers may pass, and is absent while none may, or `check` is `off`:
`approved` (a signed release, on a computer an admin approved) or `signed` (any signed release). A
desktop app proves itself for the check only while it is there. On a verdict given to a computer, `app.version` is
the version of the release it proved, in place of `versionCode`: the app proves itself again when
`state` is `none`, and when its own version is not `version`.

1. The app keeps one P-256 key for each server and account, made on first use and kept where
   only it can read it (the desktop wallet, or a TPM). The key's fingerprint is the SHA-256 of its
   SubjectPublicKeyInfo DER, and it is what an admin approves: a new key is a new computer.
2. `POST /app/challenge`, as above.
3. The key signs, with ECDSA and SHA-256, the UTF-8 text

       matty-desktop-check 1
       <origin>
       <user id>
       <challenge>
       <manifest digest>

   lines joined by a single line feed, with none after the last: `origin` and `challenge` as above,
   and the lower-case SHA-256 of the release manifest's exact bytes. For
   `https://chat.example.com`, user `uid-alice`, challenge
   `AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=` and a manifest whose digest is
   `28b526084ee16e4b19948c7ca88add49ecc3d7e89194f668b612bc6d47cd4fcf`, the SHA-256 of the text is
   `771be2dbe1fd642a5087f12eaf2b81ae0cfd12c1d741f2adc0cbe26c515522d0`.
4. `POST /app/attest` with `{"challenge", "origin", "desktop": {"manifest", "rsa", "mldsa87", "key",
   "signature"}}` and no `chain`: `manifest` is the release's manifest as text, the rest base64: its
   two signatures raw, the public key as SubjectPublicKeyInfo DER, and the signature as ASN.1 DER.
   The body may be 512 KiB. The `User-Agent` says the same version as the manifest.

What passes, in this order: the origin is the Site URL's; computers may pass; the key is P-256 and
signed this challenge; both signatures over the manifest verify against Matty's two certificates (see
"A signed release"); the manifest is as described there, but of `kind plasma`; the version the
`User-Agent` says is the manifest's; and, with `approved`, the key's fingerprint is on the admin's
list. The reason for one that is not on it names the fingerprint, for the person to give an admin. A
pass stops counting, as `none`, once computers may no longer pass or its fingerprint is taken off the
list.

**For the achievement (4.14.0).** Any proof above also earns the achievement `plasma`
([Awards and the boards](#awards-and-the-boards)) once the release and the key's signature hold, on a
computer no admin has approved too. While `desktop` is absent no proof is sent for the check, so
`app.earn` asks for one: it is `"plasma"` when a proof would earn the reader the achievement
(`fixtures/access-app-earn.json`), and absent when they have it, when they are not one the boards count,
when achievements are off, when `desktop` is there and when `check` is `require`. It is said to a client
whose `User-Agent` begins `Matty/` and names Linux, in `/access` and `/me`, and to no other. A desktop app
that has a signed release then sends its proof by the same steps. The answer is the one of a server that
accepts no computer (`unverified`, with the reason), whatever the proof is worth, nothing of it is kept,
and `app` says `none` as before. So the client shows nobody that answer, and does not try again in the
same run once it has one: `earn` is gone from the next reading when it worked. A `503` is a server that
could not keep the achievement: the proof is worth sending again, later.

An app without a signed release has nothing to send, and does not ask for a challenge. The manifest and
its signatures are in every copy of a release, so they do not show what is running: only the
approved key tells one computer from another, and nothing here tells what that computer runs.

## A minimum Matty

An addition to revision 4, from 4.4.0: `minimum` in the `app` of `GET /access` and `GET /me`, and
the refusal `app_outdated` (`fixtures/access-app-minimum.json`, `fixtures/refusal-app-outdated.json`).
Only a client whose `User-Agent` begins `Matty/` is ever refused by it.

`app.minimum` is the minimum in force, for everybody, whatever `app.check` is, and is left out
while there is none. An admin sets **Minimum Matty version** (under **App check**) to no minimum, to
a version `N.N.N`, which is then the minimum, or, from 4.5.0, to the latest release of Matty: the
newest release on GitHub that the server knows, which it looks for once a day and when an admin
asks, and none until it knows one. A setting that is neither counts as none. When a look finds
another version, every node answers it within seconds, and the server sends the `me` event to
everybody once. The server reads a Matty's version from its
`User-Agent`: what follows `Matty/` up to the first space, with a `-…` or `+…` ending left out
(`Matty/0.1.32-debug (Android 17; Mattermost client)` is 0.1.32), compared with `minimum` part by
part. A request whose `User-Agent` begins `Matty/` with a version older than `minimum`, or with no
version that can be read, is refused on every route of the plugin's API but the ones the app check
leaves open (`GET /access`, `GET /me`, `GET /release`, the two app check routes, `DELETE /me/push`,
`POST /voice/leave` and, from 4.14.0, the `GET /gifs/` routes), before the app check is asked, with `403`, `Cache-Control: no-store` and
`app_outdated`: "This server needs Matty 0.1.32 or newer. You have 0.1.31.", without the second
sentence when the version cannot be read. The static files and the Twitch, Steam and Hytale connect
pages and their callbacks are outside this gate and the app check's alike. A request that does not
say it is Matty, the web panel's among them, is never refused by it.

When the setting changes what is in force, the server sends the `me` event to everybody, and a Matty
asks `GET /access` again. A voice session keeps the version its `POST /voice/join` said; when a
minimum comes into force or changes, every session joined from a Matty that does not meet it ends
with `end` `off` and the refusal's sentence as `reason`, and a session joined by a client that did
not say it is Matty stays. A join from such a Matty that was still connecting to the voice server
then ends its session the same way and is answered as the gate answers: `403` `app_outdated`, with
the sentence and `Cache-Control: no-store`. A Matty older than `minimum`, told so by `GET /access` or by the refusal,
closes that server until it is updated, and reads `GET /access` again to know when it may open it,
since an admin may lower or clear the minimum.

The minimum stops the plugin's routes and voice, and nothing else: a push registration made before
it keeps receiving pushes, and the `streams` event, sent to every open client, still reaches an old
Matty, which cannot play from it. With `app.check` at `off` or `report`, the version is the
client's own word: a changed copy can say any version, or not say it is Matty at all, and then
neither the minimum nor the app check refuses it.

From 4.5.0, with `app.check` at `require`, the minimum also goes by what the phone proved. A
verdict keeps the version the client's `User-Agent` said in its `POST /app/attest`, beside the
attested `versionCode`; a pass kept without it counts as given under rules that have changed (state
`none`), so that the client proves itself again. After the two refusals above, a request saying it
is Matty from a session whose pass carries a version older than `minimum`, or none, is refused with
`403`, `Cache-Control: no-store` and `app_unverified`: "Matty answers only the official Matty app,
and this copy has to be checked again: this server needs Matty 0.1.33 or newer, and this phone last
proved Matty 0.1.32." (the server's name for the plugin first, and without the last part when no
version was kept). To a Matty whose `User-Agent` meets the minimum while its session's pass is
refused this way, `GET /access` and `GET /me` say `none`, with that sentence (see "The app
check"). A session whose pass carries a version that meets `minimum` passes whatever its
`User-Agent` says now, as long as the first refusal lets it through, and is told `verified`. A
voice session held by a join from a session whose pass is refused this way ends with `end` `off`
and that sentence when a minimum comes into force above what it proved, and a join is refused as
the gate refuses. A client that was just updated proves itself
again because its version code is no longer `versionCode`, and passes.

`GET /admin/appcheck` is the System Console's card, for system admins (`403` otherwise): the
setting `check`, `minimum` while one is in force, `minimumFrom` (`setting` or `latest`, left out
for none), `latest` while the setting is the latest release (`{version?, lookedAt?, trouble?,
troubleAt?}`, times in ms, the trouble left out from the next look that works), `byWord` (true
while a minimum is in force and `check` is not `require`), `problem`, and `people`, each with its
sessions' verdicts, `said` among them, the version kept with the verdict. From 4.5.0,
`POST /admin/appcheck/latest` looks for the newest Matty at once and answers the same: `409
conflict` while the setting is not the latest release, `429 rate_limited` within a minute of the
last look anybody asked for (`retryAfterMs` is what is left of that minute, at least 1000), `503
store` when the store did not answer.

## A refusal

Every refusal, from every route, is one body (`fixtures/refusal-*.json`):

```jsonc
{
  "error": "Too many tries. Wait a few minutes, then try again.",  // a sentence a person can read
  "code": "rate_limited",                                          // a stable word for what was refused
  "retryAfterMs": 180000                                           // only with a refusal that is about time
}
```

- **`error` is the wording.** A client shows it as it is sent. It keeps words of its own only for no
  answer at all (no network, the plugin restarting). For the link, playback and the schedule, neither
  client keeps a table of sentences by code: the lock screen and Matty each did, word for word, and
  the server now says those sentences itself. The web panel still words its clip and soundboard
  refusals itself (`clipErrorCopy`, `refusalLine`), and shows the server's sentence only for a code it
  has no words for: kept in this release so that it reads as it did.
- **`code` is always there**, and is what a client acts on. A refusal whose handler names none
  carries its status's: `bad_request` (400), `signed_out` (401), `forbidden` (403), `not_found` (404),
  `method_not_allowed` (405), `conflict` (409), `gone` (410), `too_large` (413), `rate_limited` (429),
  `unreachable` (502), `unavailable` (503), `failed` (anything else).
- **`retryAfterMs`** is how long until asking again can work, read from the meter that refused.
  Left out when the refusal is not about time.

The codes a client of the routes above meets:

| Code | From | Means |
| --- | --- | --- |
| `app_outdated` | every route of the plugin's API but `GET /access`, `/me`, `/release`, the two app check routes, `DELETE /me/push`, `POST /voice/leave` and `GET /gifs/…`, to a request saying it is Matty, while a minimum Matty version is set, from 4.4.0 | This Matty is older than the server's minimum, or says no version that can be read; the sentence names the version needed. Asking again works once the app is updated or the server's minimum allows it: read `GET /access` again (see "A minimum Matty"). |
| `app_unverified` | every route but `GET /access`, `/me`, `/release`, the two app check routes, `DELETE /me/push`, `POST /voice/leave` and `GET /gifs/…`, to a request saying it is Matty, while the app check is `require` | This session's Matty has not passed the app check: not checked yet, or checked and failed (the sentence says which); or, from 4.5.0, it passed with a version older than the minimum in force, or with none kept ("… has to be checked again: this server needs Matty 0.1.33 or newer, and this phone last proved Matty 0.1.32."). Prove it (see "The app check") and ask again; a Matty that failed for what it is (another certificate, an unlocked phone) fails again. |
| `locked`, `watch_only` | any route that is not open | The reader may not do this: not let in at all, or let in to watch where a link is needed. Ask `GET /access` again (duty 3). |
| `store` | any | The server could not read or save just now (its app check records among them, while the app check is `require`), or, from `PUT /me/push`, its confirm and its test, push is switched on but the server's push key is not ready yet. Worth trying again: a client keeps what it still has to send. |
| `rate_limited` | any metered route | Too often. `retryAfterMs` says when. Not with the GIF picker's, which is GIPHY's own limit. Never from `DELETE /me/link`, `DELETE /me/banner`, the Twitch, Steam and Hytale disconnects (`DELETE /twitch/link`, `/steam/link`, `/hytale/link`) or dismissing their notices, which no meter stands in front of. Leaving or cancelling a plan, clearing What's on?, going back to Automatic and removing your own sounds share their route's meter (the schedule's, What's on?'s, the award picker's, the soundboard's edits), whose wait is seconds and is given in `retryAfterMs`. |
| `bad_request`, `too_long`, `not_accepted`, `bad_name`, `unreachable`, `not_configured` | `POST /me/link` | The token was unreadable, too long, not Broadcast Box's, for a stream name that cannot be used, could not be checked, or the plugin is not set up. |
| `not_yours` | `POST /me/link`, from 4.15.0 | The token was made here for somebody else, whose stream it stays. |
| `blocked`, `guest`, `linked`, `not_made`, `gone`, `off`, `session`, `busy`, `unreachable`, `store`, `rate_limited` | the `/me/publish-key` routes, from 4.15.0; `blocked` and `guest` from `POST /me/link` too, for a token made here | See [setting up streaming](#setting-up-streaming). |
| `not_live` | `POST /whep` | No such stream on the air now. A player may ask again in a moment. |
| `bad_offer` | `POST /whep` | The offer is not one Broadcast Box can serve (the `POST /whep` row says exactly what is refused), or is over 64 KiB. Asking again with the same offer never works. |
| `unreachable`, `not_configured` | `POST /whep` | Broadcast Box did not answer, or the plugin is not set up. |
| `not_live`, `chat_off`, `not_watching`, `gone`, `not_yours`, `bad_request`, `rate_limited`, `store` | the `/stream-chat` routes, from 4.17.0 | No such stream on the air; its chat is off; the caller isn't watching it; the message isn't there any more; it is somebody else's; it can't be sent as it is, and the sentence says why; too fast; Mattermost did not answer. See [chatting with a stream](#chatting-with-a-stream). |
| `bad_image`, `too_large`, `forbidden` | `POST /me/banner` | Not a WebP that does not move, a JPEG, a PNG or a GIF that is what its `Content-Type` says, or with a side under 64 or over 2400 pixels, or a GIF with too many frames or pixels; over 2 MiB (8 MiB for a GIF); a guest account or a bot. Asking again with the same picture never works. |
| `bad_crop` | `POST /me/banner`, `PUT /me/banner/crop` | The crop is not one: not four plain decimals, outside the picture, too thin, far from three wide by one high on the picture, or (for the `PUT`) a body that is not exactly `{"crop": …}` with at most a `"v"` beside it. The rules are under "Profile banners". Asking again with the same crop never works. |
| `not_found` | `GET /banner`, `PUT /me/banner/crop` | Nobody's banner at that `user` and `v`: none, or not that one any more. For the `PUT`: the reader has no banner whose crop could change. |
| `bad_look` | `PUT /me/look`, `POST /me/look/picture`, from 4.8.0 to 4.11.0 | Never from 4.11.1, which moves such a background instead. No text could be read on the row the look would make: a background in the middle between light and dark, or one too near the middle to carry text over a picture. The sentence says to choose a darker or a lighter background. Asking again with the same colours never works. |
| `bad_image`, `too_large`, `bad_crop`, `forbidden`, `conflict`, `not_found` | the picture behind a name's routes, from 4.8.0 | As for a banner, by the picture behind a name's own limits (see "Profile looks"); `conflict` also while pictures behind names are off. |
| `conflict` | `PUT /me/banner/crop` | The body names, by its `v`, a picture that is not the reader's banner any more: another device set a new one while this part was being chosen. Nothing changed. Asking again with the same `v` never works; read `GET /banners` again and choose a part of the new picture. |
| `clip_gone` | the clip routes | The clip has expired or been deleted (`410`). |
| `conflict`, `bad_request`, `forbidden`, `store` | `GET /people/seen`, from 4.6.0 | Last seen is off; the `id` is not a user id; the reader is a guest; Mattermost did not answer. |
| `bad_choice`, `full`, `busy` | `POST /awards/display` | Not up to four awards, each once; no room for another person's choice; too many changes at once, worth trying again. |
| `off`, `bad_request`, `store` | `GET /levels` and `GET /levels/person`, from 4.8.0 | Levels are off; the `id` is not a user id; the levels could not be read. |
| `conflict`, `bad_request`, `not_found`, `rate_limited`, `store` | `POST /twitch/watch`, from 4.6.0 | Playing Twitch inside Matty is off or cannot run at this Site URL (the sentence says which); not a Twitch login; a channel this server does not follow; too many; the store did not answer. |
| `gone`, `full`, `own_plan`, `busy`, `not_yours` | the schedule routes | The plan is no longer there, has no room, is the caller's own, is being changed by too many at once, or is somebody else's to change. |
| `bad_request`, `full`, `rate_limited`, `store` | `PUT /me/hours` and `GET /free-times`, from 4.14.0 | Something in the hours, or the `zone` or `at`, is not one, and the sentence says what to change (`fixtures/refusal-hours-days.json`); the server already keeps the hours of 100 people; too often; not saved or read just now. |
| `unavailable`, `not_found`, `voice_denied`, `voice_refused`, `conflict`, `bad_request`, `too_large` | the voice routes, from 4.3.0 | Talk is off or the voice server cannot be reached; no such channel; the voice server kept the reader out of the channel; the voice server refused the reader's connection; not in voice. See [Talking from Matty](#talking-from-matty). |
| `conflict`, `rate_limited`, `store`, `stopping`, `unreachable` | `POST /admin/update/bundle`, from 4.4.0 | Updates are off, no newer version is known or it cannot be installed from here; asked for too soon, or one is being prepared; the store did not answer; the plugin stopped while it got the bundle; the download or the check failed. Each sentence is to be shown as it is. See [Plugin updates](#plugin-updates). |
| `confirm`, `conflict`, `bad_setting`, `store` | `PUT /admin/settings/form`, from 4.10.0 | The change would shut somebody out and has to be confirmed; the settings are not those the change was made from; a setting cannot hold what was sent; the app check's records did not answer. Nothing is saved. See [The settings page](#the-settings-page). |

Connecting Twitch, making clips and the soundboard have codes of their own, each in a table in its
section: [connecting Twitch](#connecting-twitch), [clips](#clips) and
[the soundboard](#the-soundboard).

## The reader's own document

`GET /me` is what the server holds about the reader, and how the panel is set
(`fixtures/me-linked.json`, `me-locked.json`, `me-whip.json`). `GET /access` is the smaller read
that every screen needs. A client reads `GET /me` for what only it has, and again after the `me`
event. It is `Cache-Control: no-store`.

**Without the stream key.** From 4.11.0, `GET /me?key=no` is the same document with no `streamKey`
in it: the field is absent, not empty (`fixtures/me-linked-no-key.json`). A client with no use for
the key asks this way and never holds it. Only `key=no` does this. Any other value, and anything
else in the query, is ignored. 4.10.0 and older ignore the query and send the key, so a client that
wants no key asks only a server whose `version` is 4.11.0 or later.

`contract`, `version`, `name`, `artwork`, `release`, `app`, `configured`, `everybody`, `can`, `whip`,
`gifSearch` and `publishKey` are as on `GET /access`. The rest:

| Field | There | What it is |
| --- | --- | --- |
| `userId`, `username` | always | The reader. |
| `streamKey` | always, but for `?key=no` | The name of the reader's stream on Broadcast Box. Whoever knows it can watch there, so it is a secret. `""` for a reader who is not linked, and when `access` is `unknown`. |
| `access` | always | `linked`, `letIn`, `locked` or `unknown`, as on `GET /access`. A client decides by this, never by whether `streamKey` or `clipsStreamer` is there. |
| `linkedLive` | always | The reader's own stream is on the air. |
| `popOut` | `true` or absent | The reader is linked and an admin has set a public address to watch at, so the panel offers Pop out. |
| `alsoLetIn` | for a linked reader | Whether they could still watch after unlinking. |
| `alsoMember` | `true` or absent, for a linked reader | They would be a member after unlinking, because **Let everybody in** is on. |
| `media` | for a linked reader | `{movies, games, igdb}`: which titles can be looked up here. See [titles of games, movies and shows](#titles-of-games-movies-and-shows). |
| `clipsStreamer` | for a linked reader, while the list of clips can be read | `{allowed, downloads?}`: whether the reader's stream can be clipped, and whether people may download clips of it. `downloads` is there only while an admin allows downloads. `PUT /clips/streamer` changes both. See [clips](#clips). |
| `streamChat` | for a linked reader, while the setting **Chat with streams** is on, from 4.17.0 | `{on}`: whether people can chat beside the reader's own streams. `PUT /me/stream-chat` changes it. See [chatting with a stream](#chatting-with-a-stream). |
| `twitch` | while Twitch live is on, and whenever the reader has a connection or a notice | See [connecting Twitch](#connecting-twitch). |
| `steam`, `hytale` | the same, for each | `{available, connected?, name?, url?, hidden?, blocked?, lost?, problem?}`, described in `docs/building.md`, "Native apps (Matty)". |
| `badgeEnabled` | always | The plugin sets a live badge as somebody's custom status. |
| `autoLinkByUsername` | always | A stream named after somebody's username counts as theirs. |
| `styleCodeBlocks`, `openPanel`, `noSignalGhost` | always | Settings of the web panel: whether it styles code blocks, when it opens by itself (`never`, `live` or `always`) and how often its ghost shows (`off`, `rare`, `occasional` or `often`). |
| `bannerText`, `bannerColor`, `bannerPlacement` | always | An admin's banner: its words, `""` for none; its colour, `""` for the theme's accent; and where it goes, `top` or `both`. |
| `isAdmin` | always | The reader is a system admin. |

For system admins only, and only while there is something to say, what needs their attention. A
client shows a sentence as it is sent.

| Field | What it is |
| --- | --- |
| `voiceAlert`, `voiceTalkAlert`, `birthdayAlert`, `clipsAlert`, `letInAlert`, `soundAlert`, `achievementsAlert`, `pushAlert` | A sentence each: why the voice list is missing, why talking from Matty is down, a line of the birthday list that cannot be read, reported clips and trouble with clips, the let-in list, why the soundboard cannot play, a channel achievement that cannot be read, and why Mattermost pushes to nobody. |
| `airtimeAlert` | `{missingSeconds, backupTaken, pluginVersion, halted?}`: airtime was lost and a backup has it, or airtime has stopped being written, with the reason in `halted`. |
| `ledgerAlert` | `{fansResetAt?, channelsResetAt?}`: when the hours behind the biggest fans, or behind the 24/7 channels, could not be read and began again, in ms. |
| `releaseAlert` | `{state, problem?, file?, unlisted?, unlistedFiles?}`: the plugin's files are not as signed, or its folder holds other files nobody signed. See [a signed release](#a-signed-release). |
| `updateAlert` | `{version, url}`: a newer release is out. See [plugin updates](#plugin-updates). |

## Setting up streaming

From 4.15.0. While an admin has entered Broadcast Box's admin token, the plugin makes people's
bearer tokens itself: one press gives somebody a stream of their own on Broadcast Box and links it
to their account. It is a link like any other, so it makes them `linked` and opens the whole panel.
A token somebody was given by hand is linked with `POST /me/link` as ever. From 4.16.0 an admin can
have such a stream taken over, and it counts as made here from then on, with the name and the token it had.

`publishKey` on `GET /access` and `GET /me` says what there is to offer. It is absent when there is
nothing, and always on a server that makes no tokens:

| Field | Then |
| --- | --- |
| `canMake: true` | The reader is not linked and may set up streaming here: offer it beside the place for a token, on the lock screen too. Never for guests, bots and somebody an admin has blocked. |
| `made: true` | The stream the reader has linked was made here: offer to show its token, to copy it, and to replace it. |
| `replaced: true` | Beside `made`: the token is not the one the reader was last shown, so what they stream with has the old one, which can't stream as them any more. Say so, where they will see it, until they have looked at the new one, and give no reason: it is not said here. |

`publishKey` changes with the reader's access and comes again after the `me` event. A client offers
by these fields alone, and works nothing out from `whip` or `streamKey`.

| Route | Answers |
| --- | --- |
| `POST /me/publish-key` | Makes the reader's stream and links it: `{streamKey, access, configured}`, as `POST /me/link` does. Pressed again, it changes nothing and answers the same. |
| `POST /me/publish-key/show` | `{token, whip?, replaced?}` (`fixtures/publish-key-shown.json`): the bearer token of the reader's stream, and the address to publish to when an admin has set one. `replaced: true` when it is another one than the reader was last shown, as `publishKey` said or as it was replaced by this very request, after a new password: a client goes on saying so while the token's place is open, since `publishKey` says it no more. |
| `POST /me/publish-key/new` | The same with a new token. The old one can't stream as them from then on; a stream that is running goes on, and until it stops the new token can't start one. |

None takes a body. All are `Cache-Control: no-store`, can take some seconds, and are finished even when
the client has gone. They answer a session somebody signed in with, never a personal access token
or an integration.

**The token is a password.** Whoever has it streams as that person. A client asks for it only when
the reader presses something that says so, shows it only then, and hides it again after a while; it
never stores it, logs it or puts it into a message, a notification or an address. Copied, it is
marked as sensitive where the system has such a mark. It is in no other answer, `GET /me` included.

**It is replaced without being asked** when the reader's Mattermost password changes, whoever changed it
and however, within a minute (a password kept elsewhere, with LDAP, SAML or GitLab, is not seen to
change); when their account is deactivated, becomes a guest's or is unlinked by
an admin; and, from 4.16.0, when an admin resets it. Each time the old one stops working, and `replaced` says so to a reader who is still
linked, or is again.

| Refusal | Means |
| --- | --- |
| `403 blocked` | An admin unlinked the reader, and has not allowed them to set up streaming again. |
| `403 guest` | A guest or a bot (`fixtures/refusal-publish-key-guest.json`). |
| `409 linked` | The reader has linked another stream, and has to unlink it first. |
| `409 not_made` | `show` and `new`: the token of the reader's stream was not made here. |
| `409 gone` | `show`: Broadcast Box no longer has the stream. `new` makes it again. |
| `503 off` | This server makes no tokens, or not any more. Read `GET /access` again. |
| `403 session` | Asked with a personal access token. Or `show` and `new`, on a server that does not end sessions with a new password: the reader signed in here before theirs last changed, and has to sign in again. The sentence says which. |
| `503 busy`, `503 store`, `502 unreachable`, `429 rate_limited` | Worth trying again later. |

What admins have is in [who may watch](#who-may-watch).

## Connecting Twitch

A linked reader proves which Twitch channel is theirs, and from then on is shown as live here while
they are live there. The panel does it in a window of the browser. From 4.11.0 Matty does it in a
sign-in window of its own, the way it connects Steam and Hytale: `docs/building.md`, "Native apps
(Matty)", has the steps, and what that window must and must not do.

`GET /me` has `twitch` while an admin has **Show people live on Twitch** on, and also while it is
off if the reader still has a connection or a notice, so that Disconnect can always be reached:

```jsonc
"twitch": {
  "available": true,             // Connect can be offered: it is on, and set up
  "login": "dave_tv",            // while connected: the channel's name in its address
  "displayName": "Dave_TV",      // while connected: the name Twitch shows
  "live": true,                  // or absent: live on Twitch now
  "blocked": true,               // or absent: an admin stopped this person connecting. Show nothing for it
  "lost": { "login": "dave_tv", "at": 1794430000000 },   // or absent: somebody else has proved that channel
  "problem": "..."               // or absent, for system admins only: what is wrong, as a sentence
}
```

1. `POST /twitch/app-connect` `{}` answers `{url, finishAt, expiresIn}`
   (`fixtures/twitch-app-connect.json`): the address to open in the sign-in window, always on
   `https://id.twitch.tv`; the address Twitch sends the person back to, whose path always ends in
   `/plugins/ceo.villa.matty/api/v1/twitch/callback` (a client opens no sign-in that ends anywhere
   else, nor at any other server than the one it asked: scheme, host and port are compared too); and
   how long the sign-in lasts, in seconds, 600.
2. When the window is about to go to `finishAt` (the same scheme, host, port and path), the client
   does not load it. It takes the raw query, closes the window and clears it.
3. `POST /twitch/app-finish` `{"query": "<that raw query>"}` answers `{ok: true, account}`
   (`fixtures/twitch-app-finish.json`), where `account` is what `GET /me` now has as `twitch`.

A sign-in is good for ten minutes and for one try. Only the session that started it can finish it,
and only by `app-finish`: a browser that arrives at `finishAt` with it connects nothing, and spends
it. A person who changes their mind closes the window, and nothing more is needed. Everything is
checked again when it finishes, so somebody unlinked or blocked meanwhile connects nothing. Both
routes need an interactive session, and both are `Cache-Control: no-store`. The panel's ticket and
the two pages of its window are of no use to an app.

From 4.16.0 a client can use the person's own browser instead of a window of its own, where they are
signed in to Twitch already. Matty Plasma does. `POST /twitch/app-connect`
`{"returnTo": "ceo.villa.mattyplasma"}` answers as above with the same `returnTo` beside it
(`fixtures/twitch-app-connect-browser.json`), and no other value is taken. A server before 4.16.0
leaves it out, and a client then opens nothing, because that server's page would spend the sign-in.
Otherwise the client opens `url` in the browser. The page at `finishAt` neither connects nor spends
anything here: it opens `ceo.villa.mattyplasma:/twitch?from=<finishAt>&<the raw query>`, with
`finishAt` percent-encoded and always first. The client drops all of it unless `from` is the
`finishAt` of the server it asked (compared as above) and `state` is the one in the `url` it opened.
Both are needed: a hostile server can answer with a state that is live on another, and the reader's
answer there must never reach it. The client takes `from` off and finishes with step 3.
A browser whose `User-Agent` names Android, an iPhone, an iPad or an iPod does not get that page: it
connects nothing there, and the sign-in is spent.
`/steam/app-connect` and `/hytale/app-connect` do the same, with `/steam` and `/hytale` in the
address. For Steam, the state is in the `openid.return_to` of `url`, and comes back as `state`.

`DELETE /twitch/link` disconnects, whatever the setting says, and is `{ok: true}` also when nothing
was connected. `POST /twitch/notice` says that the reader has seen `lost`, which then goes; it is
`{ok: true}` also when there was nothing to see. A notice nobody dismisses goes after 30 days.
Neither has a body, neither is metered, and both are for anybody signed in.

| Code | Status | From | Means |
| --- | --- | --- | --- |
| `locked`, `watch_only` | 403 | both | The reader is not linked. |
| `interactive_only` | 403 | both | The session is a personal access token's, a bot's or an OAuth app's. |
| `off` | 404 | both | Twitch live is off. |
| `setup` | 503 | `app-connect` | An admin has to finish setting Twitch up. A system admin is told what is missing. |
| `blocked` | 403 | both | An admin has stopped this person connecting. |
| `full` | 409 | both | 500 people are connected already. |
| `rate_limited` | 429 | `app-connect` | More than 5 tries in 15 minutes, in the panel and in Matty together. |
| `bad_request` | 400 | both | From `app-connect`, a `returnTo` this server does not know. From `app-finish`, no query could be read. |
| `expired` | 400 | `app-finish` | The sign-in was used already, took over ten minutes, or is not one of this server's. |
| `other_session` | 403 | `app-finish` | It was started by somebody else, by another session, or in the panel. |
| `cancelled` | 400 | `app-finish` | The person said no on Twitch. |
| `provider_error` | 502 | `app-finish` | Twitch did not confirm the account. |
| `purging` | 409 | `app-finish` | That channel was disconnected a moment ago and its hours are still being removed. Worth trying again in a minute. |
| `store` | 503 | both | The store did not answer. |

## The people index

`snapshot.people` is always sent, `{}` when there is nobody to say anything about:

```jsonc
"people": {
  "<Mattermost user id>": {
    "live":  "<handle>",            // on the air; the handle of the card that stands for them
    "voice": "open" | "muted",      // in voice; muted only when every one of their sessions is
    "badge": "live" | "birthday"    // the custom status beside their name is the plugin's, not theirs
  }
}
```

Each field is absent when it does not apply, and somebody with none of them is not in the index.
(A fourth, `awards`, is in "Awards and the boards".) The server works them out once, where
everything they depend on is known (`server/people.go`), and that is the only definition there is:

- **Live** is one card each: never a 24/7 channel, a paused stream or a Twitch entry their own
  stream covers; their Broadcast Box stream before their Twitch one. The red badge beside a name
  is set by the same rule.
- **A client looks people up and draws.** It does not work out who is live from the cards, or who
  is in voice from the roster: the cards and the roster are for drawing the list and the voice
  section.
- **`badge: "live"`** means the person's custom status ("🔴 Live now") was put there by the plugin
  while they broadcast. A client that says what somebody is doing (a line under their name) leaves
  that status out: it only repeats the LIVE ring. `"birthday"` is the cake, which is theirs to show.

## What somebody is doing

`GET /accounts` says it, for each person there is something to say about, and nothing else does:

```jsonc
"people": {
  "<Mattermost user id>": {
    "steam":    { "name": "...", "url": "...", "state": "online", "inGame": true, "game": "ELDEN RING" },
    "hytale":   { "name": "..." },
    "twitch":   { "login": "dave_tv", "name": "Dave_TV" },   // from 4.14.0
    "activity": { "kind": "playing" | "streaming", "title": "ELDEN RING", "source": "steam" | "panel" | "twitch" }
  }
}
```

- **`activity` is the line under a name**: "Playing ELDEN RING", or "Streaming ELDEN RING" when the
  person's own stream is of that very game, or "Streaming Quantum of Solace" when they are live and
  have tagged a movie or a show in What's on?. The server decides it once
  (`server/accounts_activity.go`): the game Steam reports, against what the card that stands for them
  on the air says it is showing (What's on?, or Twitch's category). Where What's on? was picked from
  Steam it is matched by Steam's app id, otherwise by name. While they are live, a movie or a show
  in What's on? (anything it names that is not a game) is the line, with `source` `"panel"`,
  whatever game Steam reports for them at the same time: the streamer has said what is on. Its
  `title` is the title looked up when one was picked, otherwise the words as typed. `title` is `""`
  only with `"playing"`, for a game Steam does not name. `source` is who names the title. (Added in
  3.6.1, under revision 3, as `"villanet"`; `"panel"` from revision 4. Until 3.6.1 a movie on left
  the line to Steam, or to nothing.)
- **A client prints it.** It does not put Steam's game and the stream's tag together itself, and it
  does not compare game names.
- **`twitch`, from 4.14.0, is the channel somebody connected**, whether or not they are live there: its
  page is `https://www.twitch.tv/<login>`, and `name` is how Twitch writes it. `twitch: {"on": …}`
  beside `steam` and `hytale` says whether Twitch is on at all; an older plugin sends neither. Who is
  live there stays the snapshot's to say.
- Somebody connected to no service, on the air with a game, a movie or a show on their card, is in
  `people` for `activity` alone.
- It is in `GET /accounts` because part of it is Steam's, and whatever is derived from Steam is for
  readers who may watch: it is never in the snapshot. When a stream changes it (somebody goes live, or
  picks, changes or takes down a game, a movie or a show), the `accounts` event says to read again, as when Steam does. That event is sent at
  most once in ten seconds, so after a stream starts or ends the line can follow the LIVE ring by up
  to ten seconds.
- Somebody whose Mattermost account is deactivated has no line, connected to a service or not, from
  the moment the server knows of it: at once when they are deactivated while the plugin runs, and
  otherwise at the accounts loop's next look (a minute at most), which runs only while Steam, Hytale
  or Twitch is on. Let back in, they have it again from the next look: the accounts loop's, or, with
  all of them off, the moment their stream next starts.

Two more things the snapshot says so that no client works them out:

- **`schedule[].full`**: a plan with no room for anybody else, by the server's own count of the places
  taken. A client that counted the names in `joined` would be wrong when one of them is somebody
  whose account has gone, who is left out of the names and still holds a place.
- **A clip card's `expiresAt`** (`GET /clips/cards`): when the clip goes, by the retention in force
  when the server answered; from 4.7.0, `0` for a clip kept among the three most upvoted, which
  does not go by age. Matty says "expired" by it, in both directions, and so does the web panel
  with the card in hand: past `expiresAt` is expired, and `0` never is. For a reader with no card in
  hand (not linked, or before the card is asked for), the web panel says "expired" without asking
  once the clip's age passes `clips.retentionDays`, except while `clips.keepTop` is `true`, when it
  waits for the server's mark on the post; a card with no `expiresAt` is reckoned by age too. So a
  clip kept through the grace after the retention is lowered can read expired in such a reader's
  post card while the server still serves it.

## Titles of games, movies and shows

A plan and a stream can carry a title somebody looked up, so that every client shows the same words
and picture for it. The server looks titles up; a client contacts nobody but the server.

**On a plan** (`schedule[].media`) and **on a card** (`streams[].nowPlaying.media`), absent when
nothing was picked:

```jsonc
"media": {
  "ref": "tmdb:movie:10764",     // tmdb:movie:<id>, tmdb:tv:<id>, steam:<id> or igdb:<id>
  "kind": "movie",               // movie, tv or game
  "title": "Quantum of Solace",
  "year": "2008",
  "overview": "…",               // a line or two, at most 320 characters
  "facts": "Action · Thriller · 1h 46m",
  "link": "https://www.imdb.com/title/tt0830515/",
  "source": "TMDB"               // who the title came from: TMDB, Steam or IGDB
}
```

- Every field is there, and is `""` when the server does not know it.
- `facts` is one line of at most 100 characters, parts joined by " · ": what sort of thing it is,
  then how long a movie runs, how many seasons a show has, or who made a game. Print it whole. It
  is for reading, and its parts are not promised.
- `link` is a page on IMDb, TMDB, Steam or IGDB, or `""`. A client opens it outside.
- `source` is to be named beside the title, as "Data from IGDB" and the like.
- A clip's `tag`, and a draft's, is `{category, title, media?}`: `category` is `movie` or `game`,
  `title` is what the streamer said was on, and `media` is as above without `overview` and `facts`,
  and with `year` and `link` left out when they are empty.

`GET /media/image?ref=&size=` is the picture, asked for by `ref`. The server fetches it only for a
title that is on a plan or a card here or was just found in a search, and for a linked reader also for
one on a clip or in their own What's on?. For any other, and while looking titles up is off, the
answer is `404`.

`POST /media/search` `{"kind": "movie" | "game", "q": "…"}` finds a title to pick, for a linked
reader, 40 times a minute, with `q` from 2 to 80 characters. `movie` finds shows too. It answers
`{results, unavailable?, incomplete?}`: at most 8 results, each `{ref, kind, title, year, label}`,
where `label` is "Movie", "TV series" or "Game"; `unavailable`, a sentence, when that kind cannot be
looked up on this server; and `incomplete`, `Steam` or `IGDB`, when games came from one of the two
because the other did not answer. `502 unreachable` is a search that failed. `media` in `GET /me`
says beforehand which kinds can be looked up.

## Work hours and free times

From 4.14.0. People say when they are free and when they are on holiday, and Plans says when everybody
is. The server works it out, so that every client says the same and nobody's hours are sent to anybody.

What the server keeps is the other side of it: `shifts`, the hours somebody is **not** free. Until
4.15.0 the clients asked for those, as work hours, and people wrote down when they were free instead. From
4.16.0 a client asks when somebody is free and turns that into `shifts` itself, by
[the rules below](#asking-when-somebody-is-free). The routes are the same, so this works with a server from
4.14.0 on, and an older client still reads what it finds.

**In the snapshot**, always, which is also how a client knows that this server has them at all:

```jsonc
"freeTimes": { "version": "9f2c4e1a7b3d5068" }  // moves whenever anybody's hours do; "0" while nobody ever had any
```

**The reader's own hours** (`fixtures/hours.json`), which `GET /me/hours` answers and `PUT /me/hours`
takes, without `set` and `savedAt`:

```jsonc
{
  "set": true,                                   // false, with no zone and two empty lists, before they enter any
  "zone": "America/Chicago",                     // an IANA name: the times below are on this clock
  "shifts": [                                    // at most 14
    { "days": [1, 2, 3, 4, 5], "from": "09:00", "to": "17:00" },  // 0 is Sunday, 6 Saturday
    { "days": [6], "from": "22:00", "to": "06:00" }                // ends the next morning
  ],
  "off": [                                       // holidays, at most 20
    { "first": "2026-10-12", "last": "2026-10-14", "away": false },
    { "first": "2026-12-24", "last": "2027-01-02", "away": true },
    { "first": "2027-02-12", "last": "2027-02-21", "away": false, "zone": "Asia/Tokyo" }
  ],
  "savedAt": 1791230400000
}
```

- A time is `HH:MM` on a 24 hour clock. `to` at or before `from` is on the day after, and the same time
  twice is 24 hours. No shifts is "no fixed hours": free all day. It is not the same as `set: false`,
  which is not being counted at all.
- A holiday is its first and last day, both included: at most 366 days, and the last of them at most 732
  days from today. No shift starts on one. With `away` `false` they are off work and free all day; with
  `true` they are not free at all. `zone`, left out when it is that of the hours, is where they are
  then: the days are that place's days, and so are the nights. Only one with `away` `false` has it; the
  server drops it from the others, so a client offers no time zone there.
- The server puts the days and the holidays in order, and drops holidays that are over. A client shows
  what the answer to its `PUT` says.

### Asking when somebody is free

A client shows a week to press, and exact times for whoever wants them, both of when they **are** free. The
words are in the table further down. `fixtures/free-weeks.json` holds every rule here with its cases, and
each client's tests, and the server's, go through all of them.

- **The week** has a row for each day, in the reader's own order, and three parts to a day: morning, 06:00
  to 12:00; afternoon, 12:00 to 18:00; and evening, 18:00 to 02:00 on the day after, said as "from 18:00".
  Between two and six in the morning nobody is asked anything.
- **A part** is free for all of it, for none of it, or for some of it, which is what exact times and the
  hours of an older client come to. Each says so in a word as well as in colour: "Free", nothing, and "until
  09:00", "from 17:00" or "Partly", with as much of it filled as is free.
- **A press** on a part that is free takes that back, and on any other makes it free for all of it. The name
  of a day presses its three parts and the name of a part presses it on all seven days: that makes them all
  free, or, when they all are already, none.
- **Somebody who has said nothing yet** starts with nothing chosen, which is every day busy from 02:00 to
  02:00, on the clock of their device. Save waits until something is.
- **From the week to `shifts`**: a day runs from 02:00 to 02:00. Each stretch of it that is not free is one of
  the hours, on the day it starts on, and stretches of different days with the same two times are one row
  with all of those days. Rows are in the order they are met in, from Monday to Sunday and through each day.
  What was busy between two and six stays as it was. `saved` in the fixture is the outcome.
- **Exact times** are rows of days with a time from and a time to, as `shifts` are, but of when they are
  free (`times` in the fixture), one for each stretch, those with the same two times together. A stretch that
  begins or ends at midnight, or is shorter than 12 hours and does not begin at 02:00, is what somebody typed
  and stays whole. Out of any other, which is evenings and the mornings after them, the hours from two to six
  are left out wherever it has all of them. A stretch that begins or ends at midnight is then cut at every midnight,
  and any other longer than 24 hours into rows of 24. In a week free throughout nobody typed anything. Changed,
  they are the whole answer: everything outside them is not free. A new row is 18:00 to 23:00 with no day.
- **Whether anything was changed** is asked of the week and not of its rows: two lists of `shifts` that leave
  the same minutes free are the same. A row of exact times with no day yet counts once its times are no longer
  those of a new row.
- **Holidays** start tomorrow, one day long and `away`. The time zone is the device's, and is only asked about
  behind a press; over the week a client says when the two differ.

### When everybody is free

**The answer** (`fixtures/free-times.json`): `GET /free-times?zone=<IANA name>`, the zone being
the one the client shows times in, with `&at=<ms>` for a time the reader is choosing, and `&plan=<id>` for
the plan it would move, which then keeps nobody from it. It needs `X-Requested-With`, since it is asked for
and not loaded.

```jsonc
{
  "people": [{ "userId": "…", "who": "Bob" }],   // who entered hours and counts, by name; maybe the reader too
  "days": [                                      // fourteen, from the reader's today
    { "date": "2026-10-07",
      "best": {                                  // absent when no time that day suits enough people
        "start": 1791428400000,                  // when to start
        "from": 1791428400000,                   // the stretch around it in which nobody else drops out,
        "to": 1791435600000,                     //   midnight at the latest, or two hours after start if that is later
        "out": ["…"],                            // who isn't free, [] when everybody is
        "holiday": ["…"],                        // those of them who are away on holiday; absent when none is
        "clocks": [{ "userId": "…", "offset": 60 }]  // whose clock differs from the reader's, in minutes ahead of UTC;
                                                 //   nobody who is in holiday
      } }
  ],
  "pick": "2026-10-05",                          // the best of the days; absent when none has a best
  "asked": {                                     // only for an at in the next ninety days
    "start": 1791421200000, "out": ["…"],        // with holiday and clocks as above
    "better": { … }                              // as a best; absent when nothing close by suits more people
  }
}
```

- **Free** is not at work, not away on holiday and not in on another plan (for three hours from its start) at
  any time in the two hours a stream is taken to last, and it does not start between one and eight in the
  morning where they are. A best has at least two people free, and half of everybody; of those the time
  fewest are out, nearest to eight in the evening for the people who are free. `better` is the time fewest
  are out within three days of `at`: of those on the nearest day, and there at the nearest time of day, a
  time before four in the morning counting with the evening before it.
- **What others learn of somebody** is this answer and, from the achievement `freetimes`, which everybody
  signed in may read, that they entered something at all. No more than that: whether they are free, whether
  they are away on holiday, and what their clock reads, but not where they are away to. Never that they work
  then, and never what they entered. A client says so where the hours are entered.
- **When to read it**: when Plans opens, when `snapshot.freeTimes.version` or `snapshot.schedule` moves
  while it is open, once a `best` it holds has begun or the reader's day has turned, and as a time is
  chosen, once the choice has rested for a third of a second. A read that fails leaves what is there.
- **Who sees it**: a reader who is linked, or a member whose `can` holds `join`. Somebody let in only to watch, and
  somebody locked, is shown none of it.

**The words**, the same in every client. Names are `who`, as they are, also at the start of a sentence; the
reader is "you", last, and "You" at the start.

| When | Say |
| --- | --- |
| a best, nobody is out | Everyone’s free |
| a best, one or two are out | All but bob · All but bob and erin · All but bob and you |
| a best, more are out | 5 of 8 free |
| `asked`, nobody is out | Everyone’s free then |
| `asked`, all are out | Nobody’s free then |
| `asked`, one or two are out, all of them in `holiday` | bob is on holiday then · You’re on holiday then · bob and you are on holiday then |
| `asked`, one or two are out | bob isn’t free then · You aren’t free then · bob and you aren’t free then |
| `asked`, more are out | 3 of 8 aren’t free then |
| after any of them but “on holiday then”, when somebody is in `holiday` | bob is on holiday · You’re on holiday · bob and erin are on holiday · 3 people are on holiday |
| after that, `clocks` | 02:00 for erin · 11:00 for bob and carol · 13:00 for 3 people |
| `people` is empty | Nobody has added their free times yet. |
| only the reader is in `people` | Only you have added your free times so far. |
| only one other is | Only bob has added free times so far. |
| two or more are, and no day has a best | No time in the next two weeks suits enough people. |
| a day without a best, to a screen reader or where a remote passes over it | No good time |
| `better`, to take with a press | Today 20:00 · Everyone’s free · Tomorrow 20:00 · All but bob · Fri 20:00 · 5 of 8 free |
| over the days, where two or more are in `people` and a day has a best | The best time each day for bob and you · The best time each day for bob, carol and you · The best time each day for 8 people |
| the same, and no day has one | Added so far: bob and carol · Added so far: 8 people |
| under the days, what their colours are | Everyone’s free · Some can’t |
| there too, where a press puts the day's time into a form | Pick a day to use its time |
| to a reader who is not in `people`, where two or more are | You’re not counted yet. |
| on the button for them under that, or under the line that says nobody or only one other is | Add your free times |
| on the button for a reader who is in `people` | Your free times |
| once theirs are saved for the first time | Saved. You’re counted now. |
| over the week to press | Pick when you’re usually free. It repeats every week. |
| over it, when the time zone is not the device's, with a button | These are New York times, and this device is in London. · Use London |
| the parts of a day | Morning, 6:00–12:00 · Afternoon, 12:00–18:00 · Evening, from 18:00 |
| in a part | Free · until 09:00 · from 17:00 · Partly |
| under the week, and under the exact times | Set exact times · Back to the week, and Add other times |
| while nothing is chosen, which can't be saved | Pick at least one time you’re free. |
| a row of exact times without a day, which can't be saved | Choose at least one day for each of your times. |
| more rows of `shifts` than 14 | That’s more different times than there’s room for. Use the same times on more days. |
| under those, before there is a holiday, and once there is one | Going away? Add a holiday · Holidays, Add a holiday |
| the two kinds of a holiday, `away` `true` first | Away · Free all day |
| the time zone, with a button | In London time, 17:10 now · Change |
| under all of it | Others only see that you added these, whether you’re free or on holiday at a time, and your local time. |
| to remove all of it, and before it is done | Remove my free times · Remove your free times? |
| in the search for a time zone, and when it finds nothing | Search for a city · Not in the list. Try a bigger city with the same time. |

- The first row that fits is the one to say. The pieces are joined by “ · ”: “bob isn’t free then · 13:30 for
  carol”.
- A client says neither "work hours" nor "busy" to anybody: it asks for one thing only, when they are free.
- `clocks` are said by what they read: one for each reading, the earliest of them first, by day and then by
  time, with the weekday after the time where it is another day there (“05:30 Sat for bob”). One or two people
  are named, more are counted. Three readings at most, and then how many readings are left: “and 2 more”.
- Up to three who are counted are named. Whoever is not among them has entered nothing, and “everyone” is
  these people: that is what the line is for.
- A client that puts the time of a chosen day straight into a form says it once, under the time in the form,
  and not under the days as well.

## Awards and the boards

Who holds which award, which of them go beside a name, and what a profile says are decided on the
server (`server/awards_decide.go`), where the boards, the medals, the fans, the achievements and
everybody's choice are in hand. A client draws what it is given: it maps an award to its artwork,
writes a figure the reader's way (seconds as a duration, `YYYY-MM` as a month), and works out
nothing about who holds what.

**In the snapshot**, because every screen with a name on it needs them at once:

```jsonc
"boards": { "version": "3f2a…" },              // when to read GET /boards again: see below
"people": {
  "<Mattermost user id>": {
    "awards": [                                 // beside their name, in this order, at most four
      { "id": "alltime", "kind": "alltime", "rank": 2, "label": "2nd for airtime, all time" },
      { "id": "ach:streamed", "kind": "ach", "family": "streamed", "tier": 3, "label": "Streamed 100 hours" }
    ]
  }
},
"streams": [ { "handle": "…", "awards": [ … ] } ]   // the same, on a Live now card
```

- `people[id].awards` is the person's own choice, or Automatic for somebody who never chose (the
  crown, this month's calendar, the Top Snooper's binoculars and the Best Clipper's clapperboard,
  whenever held). An award chosen and not held now is left out. Nobody's choice itself leaves the
  server, only what it comes to.
- `streams[].awards` is a card's set: the person's choice with the card's own places, or, on
  Automatic and for a card with no person, the crown and the calendar at the card's places and the
  binoculars on the Top Snooper's own Broadcast Box card. A 24/7 channel has none.
- `kind` picks the artwork: `alltime` (a crown) and `month` (a calendar) with `rank` 1 to 3;
  `snooper`; `clipper`; `past` (a past month's medal, `rank` its best place); `fan`; `ach` (an
  achievement's coin, by `family` and `tier`). `label` is what it says to a screen reader.
- The families are `streamed`, `snooped`, `podium`, `thumbs`, one `ch-` and twelve hex for each 24/7
  channel with a line, from 4.16.0 `freetimes`, for adding one's free times, from 4.18.0 `steam`, `twitch`
  and `hytale`, for connecting an account there, and from 4.14.0 `android` and `plasma`, Matty's official
  apps. A client that has no coin for a family draws one it has.
- The clapperboard beside "Clipped by" is drawn for whoever has a `clipper` award in
  `people[id].awards`: beside the name is beside the name.

**`GET /boards`**, for whoever is looking at a board or a profile (`fixtures/boards.json`):

```jsonc
{
  "version": "3f2a…",
  "allTime": [...], "allTimeTotal": 12, "month": [...], "monthTotal": 7, "monthLabel": "November 2026",
  "monthMedals": [...],
  "watchBoards": true, "watchAllTime": [...], "watchAllTimeTotal": 9, "watchMonth": [...], "watchMonthTotal": 4,
  "bestClipper": {...}, "fans": [...], "fansOn": true,
  "achievementKinds": [...], "achievements": [...],
  "people": {
    "<Mattermost user id>": {
      "rows": [                                 // their whole record, as their profile shows it, in this order
        { "kind": "board", "id": "alltime", "rank": 2, "title": "Runner-up", "board": "All time", "seconds": 1483200 },
        { "kind": "board", "id": "snooper", "rank": 1, "title": "Top Snooper", "board": "All time", "seconds": 90000, "doing": "watching others" },
        { "kind": "clipper", "id": "clipper", "rank": 1, "title": "Best Clipper", "upvotes": 142, "clips": 9 },
        { "kind": "fan", "id": "fan:<streamer id>", "rank": 1, "title": "Biggest fan of Dave", "streamerId": "…", "streamer": "Dave", "hours": 41 },
        { "kind": "achievements", "id": "achievements", "rank": 0, "title": "Achievements", "steps": [ { "id": "streamed", "tier": 3, "name": "Streamed 100 hours" } ] },
        { "kind": "months", "id": "past", "rank": 1, "title": "Monthly champion", "gold": ["2026-08", "2026-03"], "tallies": [ { "rank": 3, "months": ["2026-02"] } ] }
      ]
    }
  }
}
```

- Everything above `people` is as the snapshot carried it until 3.6.0, under the same names. Each is
  left out while its feature is off, as before.
- `achievementKinds` is the ladder of each family that is on: `{id, name, unit, tiers, names}`, `tiers`
  lowest first in `unit`, and `names` what each step is called. `unit` is `hours`, `months`, `thumbs`,
  from 4.16.0 `once`, something somebody has done or not, from 4.18.0 `account`, an account somebody has
  connected or not, or, from 4.14.0, `app`: an official app, which somebody has opened or not. The last three
  have one step, `1`, and no figure worth writing: a client says "Added" for the step of `freetimes`,
  "Connected" for an account's and "Official" for an app's, and to a reader without it what to do ("Add your
  free times to get it.", "Connect your Steam account to get it.", with the family's `name`, "Open the
  official app on your phone to get it."). Only a linked reader can connect an account, so a client says
  "Link your stream, then connect your Steam account to get it." to any other. `GET /achievements/mine` gives such a family as `value` 0 and
  `next` 1, or 1 and 0.
- `freetimes` is held by whoever has saved anything with `PUT /me/hours`, for as long as it is saved. It
  says that and no more: a client says "Added their free times" of it, and nothing about what they are.
- `steam`, `twitch` and `hytale` are held by whoever has an account connected there, for as long as
  `GET /accounts` has it, and are in the list only while that service is on. Each says that and never which
  account: a client says "Connected their Steam account" of it.
- `people[id].rows` is the whole record whatever the person shows beside their name, for everybody
  who holds anything (at most 500 people hold achievements here: past that, some who hold only
  `freetimes`, an account's or an official app's are left out, though `GET /achievements/mine` tells them
  they have it); `people` is
  `{}`, never absent, when nobody does. A row carries the facts of its own `kind` and nothing formatted. `rank` is the place that tints the row (0 for the
  achievements, which have none). Months are newest first.
- **When to read it.** When a board or a profile is opened, with the tag of the copy in hand; again
  each minute while a board stays open (the web panel's Trophies card, Matty's Boards tab), since
  the seconds on a board tick, and not while a profile does; and whenever
  `snapshot.boards.version` is not the `version` of the copy in hand. A client that draws from the
  boards outside a board or a profile reads them as soon as the first snapshot names a version: the
  web panel does, as its page starts, because its header and its cards draw from them. Matty draws
  nothing from them until somebody looks, and reads nothing until then. That word moves when anything
  in the boards changes other than a board's seconds: a place, a name, a medal, a fan and their
  whole hours, a step, a vote for the Best Clipper. So nothing but seconds is ever behind in a copy,
  and a client with nothing open asks nothing while they tick. It is a marker and says nothing of what
  moved (from 4.18.0 it is made with a secret of the server's, so it can't be used to check a guess), and a
  client only ever compares it.
- It is open to everybody signed in, as the snapshot is: a profile outside the panel shows
  somebody's record to every reader, as it always has. Who has connected an account is for those who may
  open the panel, as `GET /accounts` is, so somebody whose `GET /access` says `locked` is answered without
  `steam`, `twitch` and `hytale`: not in `achievementKinds`, in `achievements` or in anybody's `rows`. The
  `version` is the same and the tag another, so a client sends the tag it was given. It does let go of its
  copy the moment its reader's access becomes `locked`, as it does of `GET /accounts`, and reads again then,
  and once more when they are let in or unlock: the version won't have moved for either. Where the server
  can't tell just then who may see them, it answers a tagged read `503 store`, and the client keeps its
  copy. Only where somebody chose one to show beside their name does everybody see it, in the snapshot. No
  name, status or address of an account is here for anybody.

`GET /awards/mine`, for a linked reader choosing what shows beside their own name, and from 4.8.0
for a member whose `can` holds `awards`, answers
`{show, readable, held}`: `held` is everything they hold now, in the order a picker lists it, each
as an award above with `short` (the words on its chip) and, where it applies, `wins` and `months`
(a past month's medal) or `streamer` and `hours` (a biggest fan). `show` is what they chose, by id,
in order (`fixtures/awards-mine.json`): it may name one they do not hold now, and `[]` is a choice to
show none. `show` is `null` for somebody who never chose, who is on Automatic
(`fixtures/awards-mine-automatic.json`). `readable` is `false` while the choices the server keeps
could not be read: everybody is shown on Automatic, and a client offers no change.

`POST /awards/display` `{"show": ["past", "alltime"]}` chooses: at most four ids, each once, in the
order they are to show. `{"show": null}` goes back to Automatic. An id is `alltime`, `month`,
`snooper`, `clipper`, `past`, `fan:<the streamer's user id>` or `ach:<family>`, and may be one the
reader does not hold yet. It answers `{ok, show}`, with what was kept. That is not always what was
sent: a family of achievements that no longer exists is left out, and an empty choice from somebody
who never chose and holds nothing stays `null`. `DELETE /awards/display` goes back to Automatic too,
and works for anybody signed in. Refusals: `400 bad_request`, `400 bad_choice`, `429 rate_limited`,
`409 busy`, `503 full`, `503 store`.

## Pictures

An addition to revision 4, from 4.12.0: what the small pictures a client sends are made of. The
`pictures` of `GET /access` is about something else, the copies of
[pictures from other sites](#pictures-from-other-sites).

**In the snapshot** (`fixtures/snapshot.json`), always:

```jsonc
"pictures": {
  "types": ["image/webp"],                    // what the uploads below take beside what they always did
  "photos": ["image/webp"],                   // what a photo in a post may be, too; absent where only a JPEG will do
  "avif": true                                // only while an admin has the AVIF test on; absent otherwise
}
```

- **`types`** is for `POST /stills`, `PUT /clips/draft/thumb`, `PUT /clips/picture`, `POST /me/banner`
  and `POST /me/look/picture`. A client sends such a picture as the first of these it can make, and
  as it did before (a JPEG) where it can make none, or where `pictures` is absent, which is a server
  up to 4.11.1. JPEG is taken everywhere as ever. A WebP is a still one; one that moves is refused
  as no picture at all.
- **`photos`** is for photos in posts, which go to Mattermost's own `/api/v4/files`. Mattermost
  makes the previews of a lossy WebP washed out: black comes out as (16, 16, 16), white as (235,
  235, 235). Where `photos` has `image/webp`, this server makes them again, in their right colours,
  when the post is made, or edited to have the photo, and before anybody is told of it. So a client
  sends a photo as a lossy WebP only while `photos` says so, and as a JPEG otherwise: a server up to
  4.11.1, one whose File Storage System is not Local file system, or no plugin at all. It is done
  for a still WebP with no EXIF and nothing to see through, uploaded by whoever posts it, of up to
  64 MB and 40 million pixels. A lossless WebP needs none of this and can be sent anywhere. One with
  see-through parts loses them in Mattermost's preview, which is a JPEG, so a client sends a PNG for
  that.
- **What a picture is, is said by its `Content-Type`** when it is loaded: a still, a clip's picture,
  a banner and a picture behind a name can each be a WebP or what it was before, whoever sent it,
  and a clip's picture made by the server is a WebP. What was kept by an earlier version stays as
  it was. `GET /banners` then says `image/webp`, and `GET /looks` `webp`.
- **`avif`** is a test, off unless an admin has switched it on (`TryAVIF`): whether AVIF is worth
  moving to. While it is there, `GET /stills` and `GET /clips/thumb` answer with an `image/avif`
  copy, once the server has made one and where it is smaller, a request whose `Accept` names
  `image/avif`, and everybody else as before (`Vary: Accept`; each form has its own `ETag`, and
  either in `If-None-Match` is a `304`). A client may then also offer the reader to send photos in
  posts as AVIF, where `photos` lets it send them as WebP. The server takes no AVIF anywhere. `GET /admin/pictures`, for system admins, is how
  the test goes on this server: `{"on": false}`, or

```jsonc
{
  "on": true, "since": "2026-12-28T12:00:00Z", // when it was switched on, or the plugin started
  "made": 41, "kept": 38,                     // copies made, and those that came out smaller
  "failed": 0, "waiting": 1,                  // these four, and all below, absent while 0
  "beforeBytes": 912345, "avifBytes": 640210, // the kept ones, as they were sent and as AVIF
  "millis": 30750,                            // how long making them all took
  "served": 212                               // copies sent
}
```

## Profile banners

One picture a person, drawn across the top of their profile. The plugin keeps the pictures; Matty
sets and shows them. From 4.6.0 the web panel sets the reader's own too, in the relink key's sheet,
by the same routes and the same rules as Matty (a still cut to three by one and sent as a WebP, or a
JPEG, of at most 1500 by 500, a GIF sent whole with `?crop=`, `PUT /me/banner/crop` to change a GIF's part); it
shows nobody else's.

**In the snapshot**, only when to read them again:

```jsonc
"banners": { "version": "8dcbaf2c3cdc1382" }   // always there; moves whenever anybody's banner is set, replaced or taken away, or its crop changes
```

**`GET /banners`** (`fixtures/banners.json`):

```jsonc
{
  "version": "8dcbaf2c3cdc1382",               // the same word as snapshot.banners.version
  "people": {                                  // always there, {} when nobody has one
    "<Mattermost user id>": { "v": "dc6f296e288355d5", "type": "image/png" },
    "<another>": { "v": "dc6f296e288355d5", "type": "image/png", "crop": [0, 0.3333, 1, 0.3333] }
  }
}
```

- `v` is a fingerprint of the picture's bytes, 16 lower-case hex. It is public, not a secret: it
  only tells one picture from another. `type` is `image/webp` (from 4.12.0), `image/jpeg`,
  `image/png` or `image/gif`.
- `crop`, from 3.8.0, is the part of the picture that shows: `[x, y, w, h]`, four numbers from 0 to
  1, fractions of the picture's own width and height, `(x, y)` the rectangle's top left corner.
  Drawn so that the rectangle fills the banner (a GIF keeps playing). Without it, the middle of
  the picture fills the banner, as before. It is written as plain decimals with at most four
  places and no trailing zeros (`0.5`, `0.3333`, `0`, `1`). `x + w` and `y + h` may come to
  `1.0001`, which rounding each number can make: draw no further than the picture's edge. A crop a
  client cannot use is to be treated as none. The fixture shows both: Alice's banner has a crop,
  the middle third of a square picture across its whole width; Bob's and Dave's have none. Setting,
  changing or clearing a crop moves the list's `version` and `ETag`, and `snapshot.banners.version`
  with them; `v` does not move, since the picture is the same bytes at the same address.
- **`GET /banner?user=<id>&v=<v>`** is the picture, exactly as it was sent: a GIF stays animated.
  It comes with its own `type` as `Content-Type`, `X-Content-Type-Options: nosniff`,
  `Content-Security-Policy: default-src 'none'; sandbox` and `Cache-Control: private,
  max-age=31536000, immutable`. It is loaded as a picture (duty 1). `404 not_found` once that `v`
  is not the person's any more.
- **`POST /me/banner`**: the picture's bytes as the body, under its `Content-Type`. At most 2 MiB
  for a WebP, a JPEG or a PNG and 8 MiB for a GIF, each side from 64 to 2400 pixels (a GIF's logical
  screen). The server sniffs the bytes and decodes their header, and both must be what the
  `Content-Type` says; it decodes nothing more and re-encodes nothing. A GIF's blocks are walked,
  not decoded: at most 300 frames, covering at most 419,430,400 pixels between them, each inside
  the logical screen, and the file must reach its trailer. A new picture replaces the
  old, which is gone at once. `201 {v, type, crop?}`. Refused `400 bad_image`, `413 too_large`, `403
  forbidden` (a guest account or a bot), `429 rate_limited` with `retryAfterMs` (6 in 10 minutes a
  person), or `503 store` (a server whose files are not on its own disk keeps no banners).
- **`?crop=x,y,w,h`** on that `POST`, from 3.8.0: the part of this picture to show, kept with it
  (a comma may come escaped as `%2C`). Each number is a plain decimal from 0 to 1 with at most four
  places (`0`, `1`, `0.5`, `0.3333`; never `.5`, `1e0`, a sign, a space, `NaN` or `Infinity`). It is
  refused `400 bad_crop` when it is not four such numbers or is given twice, when `w` or `h` is
  under `0.05`, when `x + w` or `y + h` is over `1.0001`, or when the rectangle measured in the
  picture's own pixels (`w × width` by `h × height`) is under 2.5 or over 3.5 times as wide as it
  is high (exactly 2.5 and 3.5 are accepted). For a GIF so tall that it has no such part at all
  (its whole width over a twentieth of its height is under 2.5 times as wide as it is high), a
  crop whose `w` and `h` are each at least `0.05` is still refused `400 bad_crop`, and its sentence
  says the GIF is too tall and to choose a wider one; a crop refused by its numbers alone has the
  sentence about the part, since the picture is not read yet. What the numbers are is checked before
  the meter, as the `Content-Type` is, and spends nothing; the shape is checked once the picture is
  read, and that refusal is an upload like any other refused. A picture sent without `?crop=` has no
  crop, also when the same picture had one: it is a change, as a new picture is. The answer carries
  the `crop` it kept.
- **`PUT /me/banner/crop`**, from 3.8.0: `{"crop": [x, y, w, h]}` changes the crop of the banner one
  has now, and `{"crop": null}` clears it, without sending the picture again. For a GIF above all,
  which a phone cannot cut; Matty cuts a still picture itself. The body may also name the picture
  the part was chosen for: `{"crop": [x, y, w, h], "v": "<v>"}` or `{"crop": null, "v": "<v>"}`,
  with `v` as the list writes it (16 lower-case hex digits), the two fields in either order. The
  body is exactly that object: `crop`, written once, its numbers by the same rules as the query's,
  and at most a `v`, written once, nothing else and nothing after it, at most 1 KiB; anything else
  is `400 bad_crop`, and so is a `v` that is not 16 lower-case hex digits. The same rules as the
  query's, measured on the stored picture's pixels. When the banner kept is a GIF with no such part
  at all, a crop refused for its shape, or only for a `w` or `h` under `0.05`, has the sentence
  that the GIF is too tall. `200 {v, type, crop?}`, the banner as the list
  now says it. Asking for the crop it already has (or none when it has none) changes nothing and
  moves nothing. With a `v`, the crop is set only on that picture: when the reader's banner is
  another picture now (another device set it while the part was being chosen), nothing changes,
  the list's `version` and `ETag` stay, and the answer is `409 conflict` with a sentence to show;
  without one, the crop is set on whichever picture the banner is. Refused `404 not_found` with no
  banner (with or without a `v`), `403 forbidden` for a guest account or a bot, `429 rate_limited`
  with `retryAfterMs` (30 in 10 minutes a person, a meter of its own, not the upload's; any body
  read, refused or not, spends one), `503 store` as above.
- **`DELETE /me/banner`** takes the reader's own away, its crop with it, and **`DELETE /admin/banner?user=<id>`** a
  system admin's taking anybody's away. Both answer `{ok: true}`, also when there was none, and
  neither is metered.
- **When to read it.** When a profile is opened and `snapshot.banners.version` is not the `version`
  of the copy in hand, or there is no copy; with the tag of the copy in hand. Then load
  `GET /banner` for whoever has one. A client that never opens a profile reads nothing.
- Which plugin has banners: `GET /access` says the plugin's `version`; a client offers them from
  3.7.0, and the crop from 3.8.0. Both were additions to revision 3, and every 4.0.0 has them: a client that does not know
  `crop` keeps working, and shows the middle of the picture.

## Profile looks

An addition to revision 4, from 4.8.0, while **Let people choose their colours** (`EnableProfileLooks`)
is on: the colour a person's name is drawn in, a background behind it in the member list, an accent
for their profile, and, while **Let people put a picture behind their name** (`LookPictures`) is on
as well, a picture behind their name in the member list. A client that does not read them loses
nothing.

**In the snapshot** (`fixtures/snapshot.json`), only while looks are on: when to read them again,
and whether pictures behind names are on as well:

```jsonc
"looks": {                                    // absent while looks are off
  "version": "74455fd390a4ff30",              // moves whenever anybody's look or picture does
  "pictures": true                            // while LookPictures is on too; absent otherwise
}
```

A client offers a picture behind the name only while `pictures` is there.

**`GET /looks`** (`fixtures/looks.json`): Alice chose colours alone, Bob a name on a background, and
Dave a GIF behind his name, with the part of it that shows:

```jsonc
{
  "version": "74455fd390a4ff30",               // the same word as snapshot.looks.version
  "people": {                                  // always there, {} when nobody has a look
    "<Mattermost user id>": {
      "name": "#2f6fdb",                       // as chosen; every field of an entry is optional
      "nameOnDark": "#fdfeff",                 // the name on a dark surface
      "nameOnLight": "#2665d1",                // the name on a light surface
      "background": "#163d79",                 // behind the name in the member list, as it is drawn
      "chosenBackground": "#1b4a92",           // from 4.11.1, only when background is a shade moved from it
      "accent": "#e0802f",                     // the profile's accent, as chosen
      "accentOnDark": "#e0802f",
      "accentOnLight": "#a45500",
      "text": "#ffffff",                       // with a background or a picture: every other text on the row
      "picture": { "v": "5cc144555ee5fbbe", "type": "gif", "crop": [0, 0.4167, 1, 0.1667] }
    }
  }
}
```

- Every colour is `#rrggbb` in lower case. The server works every one out; a client draws what it
  is given and never works a colour out itself, but to show a choice before it is saved.
- **Which name colour.** A client draws `nameOnDark` on a surface whose relative luminance (WCAG
  2.1) is under 0.18, and `nameOnLight` otherwise. On a row with a `background`, the surface is the
  background; on a row with a `picture`, it is the scrim's colour, the `background` or black
  without one. Elsewhere it is the client's own surface. `nameOnDark` reads at least 6.7:1 on
  black and `nameOnLight` at least 5.4:1 on white, and the one drawn on a row reads at least 4.5:1
  on it. `accentOnDark` and `accentOnLight` are the same for the accent, chosen by the surface the
  accent is drawn on. The name colour is shown only to a reader who has colorful names on; the
  background and the picture show to every reader.
- **`text`** is in every entry with a `background` or a `picture`: `#ffffff` or `#111114`, reading
  at least 4.5:1 on the row. A background where neither does, in the middle between light and dark,
  is moved from 4.11.1 on (before, it was refused): `background` is then the nearest shade of it
  where one does, and `chosenBackground` the colour as it was chosen, for an editor to start from.
  It goes toward black until `#ffffff` reads on a dark surface, or toward white until `#111114`
  reads on one that is not dark, every channel by the same whole number of hundredths of the way:
  `floor((c × (100 - n) + t × n + 50) / 100)` with `t` 0 or 255, and `n` the least that does in
  either direction (as many both ways: toward black when the colour chosen is dark). With a picture
  that can be a good part of the way: `#ff0000` is drawn as `#b30000`, `#808080` as `#b2b2b2`. A
  background is worked out for the row as it is, so the same choice may be moved with a picture
  behind the name and not without one. A client that does not know `chosenBackground` draws the row
  as readably, and may send `background` back as it was given with the other colours: the shade
  drawn, with a picture or without, is not taken for a new choice, and the colour chosen stays. On
  such a row every text and chip but a coloured name (the second line, a bot tag, a level chip, and
  the name of a reader who has colorful names off) is drawn in `text`, and dimming for somebody
  offline applies to the avatar alone.
- **The picture** is drawn to fill the row, its `crop` (as a banner's, see "Profile banners")
  filling it, or its middle without one; softened by a Gaussian blur of a standard deviation of 1
  (dp in Matty, CSS pixels in the panel), so that what it shows can still be made out (up to 4.11.0
  this said a radius of 12, which left only its colours); and under a scrim of the `background`
  (black without one) at an opacity of 0.7. The scrim over any pixel lies, per channel in sRGB,
  between `0.7 × B + 0.3 × 0` and `0.7 × B + 0.3 × 255`, B the scrim's colour, and the server holds
  `text` and the name drawn on the row to 4.5:1 on both, so the words read whatever the picture is.
  `type` is `webp` (from 4.12.0), `jpeg` or `gif`; a GIF plays only while the row shows and the app is in front.
- **`GET /look/picture?user=<id>&v=<v>`** is the picture, exactly as it was sent, with the headers
  of `GET /banner`.
- **`PUT /me/look`** `{"name"?: "#rrggbb" | null, "background"?: "#rrggbb" | null, "accent"?:
  "#rrggbb" | null}`: each colour named is set, or cleared by `null`; the others are kept; `{}`
  changes nothing. The body is exactly that object, each key once, at most 1 KiB, a colour in either
  case; anything else is `400 bad_request` "Colours are written as #rrggbb.". A colour that does not
  read is not refused: it is lightened or darkened as above, and the answer says how
  (`fixtures/look-saved.json`, the look as one `people` entry, `{}` for none;
  `fixtures/look-moved.json`, one with its background moved). Up to 4.11.0, a background no text
  could be read on, with the picture the reader had then, was refused `400 bad_look` with a sentence
  to show. `403 forbidden` for a guest account or a bot, `429 rate_limited` with `retryAfterMs` (30
  in 10 minutes a person), `503 store`. **`DELETE /me/look`** takes the reader's colours away.
- **`POST /me/look/picture`**, **`PUT /me/look/picture/crop`** and **`DELETE /me/look/picture`** are
  `POST /me/banner`, `PUT /me/banner/crop` and `DELETE /me/banner` for the picture behind the
  reader's name, with these limits: a WebP or a JPEG cut to the row, from 5 to 7.5 times as wide as it is
  high, 80 to 600 pixels wide and 16 to 100 high, at most 256 KiB; or a GIF, each side of its
  logical screen from 16 to 640, at most 150 frames covering at most 61,440,000 pixels, at most 1
  MiB, with `?crop=` from 5 to 7.5 times as wide as it is high on the picture (a GIF with no such
  part at all is too tall, in the sentence of its `bad_crop`). No PNG. Up to 4.11.0 a picture was
  refused `400 bad_look`, before anything was spent, when the background saved carried no text over
  a picture, whatever the picture; a client that has to work with such a server saves a background
  that does, then sends the picture again. Its sentences are its own ("A picture behind your name
  must be …"). `409 conflict` "Pictures behind names are off on this server." while `LookPictures`
  (or looks) is off, except for the `DELETE`.
- **`DELETE /admin/look?user=<id>`**: a system admin takes somebody's colours and picture away,
  whatever the settings say. `{ok: true}`.
- **When to read it.** When the member list or a profile is shown and `snapshot.looks.version` is
  not the `version` of the copy in hand; with the tag of the copy in hand. A client stops drawing
  looks when `snapshot.looks` goes.

## Pictures from other sites

An addition to revision 4, from 4.12.0, while **Keep copies of pictures from other sites**
(`KeepPictures`) is on: the server fetches a picture that somebody posted from another site once,
keeps it, and gives everybody the copy.

**In `GET /access`** (`fixtures/access-pictures.json`), only while there are copies to be had:

```jsonc
"pictures": { "except": ["giphy.com"] }  // sites left alone, each with everything under it; may be []
```

**`GET /picture?url=<address>`**, for anybody signed in, answers with the picture. `url` is the
picture's own http or https address, as it stands in the message, percent-encoded once. The server asks
its site over https either way.

- **What to ask for.** Every picture a client would otherwise load from another site, or through
  Mattermost's `/api/v4/image`: pictures in messages, GIFs, the pictures of link previews and of
  attachments. Not one whose host is in `except` or under a host in it, and not one on Mattermost's
  own server, this route included. An address of more than 4,096 bytes has no copy.
- **Any answer but `200` and `304` means "load it the way you did before"**: through Mattermost's own
  proxy if that is on, or from the site if the client does that. It is never a reason to show
  nothing. `404 not_found` is there is no copy and will be none for now (whatever the reason, which
  is not said); `503 unavailable` is that the server is busy, or that this person has asked for as many
  pictures as one may for now, whether or not there is a copy of this one. A client remembers neither:
  the server does, and answers the next time without asking the site.
- **The answer** is a GIF, a PNG, a JPEG or a WebP of up to 20 MB, with an `ETag` and
  `Cache-Control: private, max-age=3600`. The picture is as the site has it, so a GIF stays animated; from
  4.13.0, what the file holds besides (where a photo was taken, texts, thumbnails) is left
  out, and `Content-Disposition` has a name to save it under that says nothing about its source. A client
  that lets people save such a picture uses that name, or a random one, and never the address's. For a GIF of GIPHY's it
  is GIPHY's own animated WebP of the same clip, where there is one.
  `X-Matty-Picture: copy` marks it, and a client takes nothing else for a copy. Its kind is what
  `Content-Type` and its bytes say, whatever the address ends in: for an address that ends in `.gif` it
  can be a WebP, from GIPHY and from sites that send one there themselves. A client takes a WebP that
  moves wherever it takes a GIF, also from Mattermost's `/api/v4/image`, which a reverse proxy can answer
  with these copies (`examples/npm-picture-copies.conf`). The first answer for a picture comes when it has
  been fetched, within 10 seconds; the ones after it at once.
- **Several at a time, on connections of their own** where a client's library allows only a few to one
  server, so that a slow site holds up no other request.
- **Only from Mattermost's own pages.** A browser's request that another site's page makes
  (`Sec-Fetch-Site`) is a `404`.
- Like any picture on this server, it is asked for with the session alone (see
  [what a client must do](#what-a-client-must-do)), and only from the signed-in server.

## The GIF picker

An addition to revision 4, from 4.14.0, while **Load the GIF picker through this server**
(`ProxyGifPicker`) is on, as it is by default, and neither `giphy.com` nor anything under it is among the
sites left alone: a client's GIF picker asks this server, and GIPHY does not see who searches.

**In `GET /access`** (`fixtures/access-gif-search.json`) and `GET /me`: `gifSearch: true`, absent while it is
off. A change is told with a `me` event. While it is there, a client sends GIPHY no search and loads no preview
from it, also not when this server refuses: the picker then says what is wrong. While it is absent, a client asks
GIPHY itself, as before 4.14.0.

**`GET /gifs/trending`** and **`GET /gifs/search`** take what GIPHY's own `/v1/gifs/trending` and
`/v1/gifs/search` take: `api_key` (the client's, which it has from Mattermost), `q` (up to 200 characters),
`limit` (1 to 50), `offset`, `rating` and `lang`. One more is this server's own: `own=1` says that `api_key` is
one the person entered in the app. Without it, this server asks with the admin's key (`GiphyAPIKey`) in its place,
where there is one, and tells no client that it does. The rating is always the admin's (`GifRating`), whatever is
asked for. Anything else is left out. The answer
(`fixtures/gifs-search.json`) has the shape of GIPHY's with less in it: `data` with each GIF's `id`, `title`,
`alt_text`, `url` and `images`, then `pagination` and `meta`. In `images` are `original`, `fixed_height`,
`fixed_width`, `fixed_height_small` and `fixed_width_small`, each with `width`, `height`, `url` and `webp`.

- **`images.fixed_height.url` is GIPHY's own address, and what a client posts.** It loads nothing from it in
  the picker. `images.fixed_height.webp` is always there.
- **Every other address is a preview to load from here**: a path that starts with `/`, at the server's own
  origin, asked for with the session like any picture on this server. One can be `""` or absent, where GIPHY had
  none: such a size is left out, and not the whole page.
- **`pagination.count` is how far the list has moved on**, and the next `offset` is `offset + count`. `data` can
  have fewer GIFs, since one that can't be shown is left out, and be empty in the middle of a list. It is at its end
  where `count` is 0 or `total_count` is reached.
- `429 rate_limited` (`fixtures/refusal-gifs-limited.json`) is always GIPHY's limit for the key, so a client
  waits a while before it asks again; there is no `retryAfterMs`. `503 unavailable` is that this server is busy or
  this person has asked for too much at once: again in a moment. `502 unreachable`
  (`fixtures/refusal-gifs-unreachable.json`) is that this server does not reach GIPHY, or GIPHY refuses it or the
  key. The sentence says which.

**`GET /gifs/picture?url=<GIPHY's address>`** is one of those previews: a GIF or a WebP of up to 6 MB, by its
bytes and `Content-Type`, with `Cache-Control: private, max-age=3600`. A client asks for no picture that was not
in an answer. `404 not_found` is that GIPHY no longer has it.

**Asked while it is off**, all three answer `307` to GIPHY's own address, with the same question: for a page
whose picker was loaded while it was on. An app goes by `gifSearch`, and does not follow this with its session.

**What an app takes as an absent `gifSearch`**, when a search it had already sent is answered so: `307`, switched
off just now; `404`, a plugin that is gone or an older one; `501`, a server with all its plugins off; and `403` with
`locked` or `watch_only`, which an older plugin says of any route it does not know to somebody who has not linked
a stream, and this one never says here. It then asks GIPHY itself, until `gifSearch` is there again: so it reads
`/access` again on Mattermost's `plugin_enabled` event for this plugin, which comes after every restart. An app that
has not had an answer from `/access` yet can send its search here all the same, since the answer tells it.

A browser's request that another site's page makes (`Sec-Fetch-Site`) is a `404`. `GET /gifs/trending` and
`GET /gifs/search` are for a picker that asks, so in a browser they answer a script's `fetch`, and not a picture, a
frame or an address that is opened: a `Sec-Fetch-Dest` other than `empty` is a `404`, and without that header, as
over plain http, so is an `Accept` that names a kind of picture or `text/html`. An app sends neither header with them,
and is answered.

## Clips

The server keeps the last stretch of every stream that may be clipped. A linked person who is
watching takes that stretch as a draft, only they can see it, and they publish the part of it that
they choose. The routes for looking at clips are in the tables above. This section is what the
snapshot says about clips, a clip's fields, and making one.

**In the snapshot:**

```jsonc
"clips": { "enabled": true, "lengthSeconds": 60, "retentionDays": 30, "count": 12, "newest": 1790971200000, "version": "9f3a…", "keepTop": true },
"streams": [ { "handle": "…", "clip": "ready", "clipFrom": 1790942400000, "clipTail": 1790943000000 } ],
"clipTails": [ { "handle": "…", "title": "Dave", "userId": "…", "reason": "ended", "endedAt": 1790942400000, "until": 1790943000000, "heldMs": 60000 } ]
```

- `clips.enabled`: clips can be made now. `lengthSeconds` is the most one draft takes, 30 to 300.
  `retentionDays` is how long a clip is kept, `newest` when the newest was made, left out when there
  is none. `shareNew`, an addition, is `true` while the server shares each clip in the main chat as it
  is published, wherever its clipper may post there, and absent otherwise: an editor can say so before
  Publish is pressed.
- `streams[].clip` is how the recording of that stream is doing: `ready` (it can be clipped),
  `starting` (in a few seconds), `failed`, `full` (no room on the disk for it), `queued` (as many
  streams are recorded as may be at once), `unsupported` (its video cannot be clipped) or `off` (its
  streamer does not allow it). It is absent while clips cannot be made, and always for a 24/7
  channel and for a Twitch card. Offer Clip for `ready` alone.
- `streams[].clipFrom`, with `ready`: since when the stream has been held without a break, in ms.
  Until `lengthSeconds` have passed since then, a draft is shorter than that.
- **Clip tails.** When a stream ends or its connection drops, its last stretch is held for ten more
  minutes, for the people who were watching when it stopped. `clipTails` lists them, newest first,
  and is absent when there are none: `reason` is `ended` or `dropped`, `heldMs` is how much a draft
  would take, and `until` is when it goes. Whoever has no `userId` is a streamer nobody could name.
  `streams[].clipTail` is the same `until` on the card of a stream that dropped and came back.

**A clip's fields** (`fixtures/clip.json`), beside the ones the tables describe:

| Field | What it is |
| --- | --- |
| `startAt`, `durationMs` | When what it shows began, and how long it is. |
| `leadMs` | How much of the file comes before the clip's own start, in ms, because a video can only be cut at certain frames. Absent for none. Play from `leadMs`, for `durationMs`, and count time from there. |
| `width`, `height`, `codecs`, `bytes` | Its picture's size, what is needed to play it, and the size of its file. |
| `thumb` | The version of its picture, for `GET /clips/thumb`. Absent when it has none. |
| `clipper`, `streamer` | `{userId?, username?, displayName?, name}`. `name` is what to print, and is all there is for a stream nobody could be named for. |
| `streamNote`, `tag` | What the stream's own description and What's on? said when it was clipped. See [titles of games, movies and shows](#titles-of-games-movies-and-shows). |
| `mine`, `ofMyStream` | The reader made it. It is of the reader's stream. |
| `voted`, `reported` | The reader has. |
| `canVote`, `canDelete`, `canReport`, `canShare`, `canDownload` | What the reader may do with it. Show nothing they may not. |
| `wantsPicture` | `true` or absent: it has no picture, and this reader may send one with `PUT /clips/picture`. From 4.10.0 the server soon makes one itself, so a client may leave this alone. |
| `reports` | How many people reported it. Only in `GET /admin/clips`. |

**A draft** (`fixtures/clip-draft.json`; a list of them, `fixtures/clip-drafts.json`):

| Field | What it is |
| --- | --- |
| `id` | The draft's id. A clip published from it has the same one. |
| `handle`, `source` | The stream's handle, and `live` or `tail`. |
| `state` | `ready`, `publishing`, or `published` with the clip's id in `clipId`. |
| `createdAt`, `expiresAt` | When it was taken, and when it goes, two hours later. |
| `startAt`, `durationMs`, `requestedMs` | When what it shows began, how long it is, and how long it was to be. |
| `partial` | `true` when it is shorter because the stream had not been held for that long yet. |
| `truncated` | `true` when it is shorter because the stream's picture is too heavy for the whole length to be held. |
| `width`, `height`, `codecs`, `bytes`, `streamer`, `streamNote?`, `tag?` | As on a clip. |
| `hasThumb` | A picture was sent for it. |
| `tailReason` | On a draft from a tail only: `ended` or `dropped`. |

A draft is never seen half made. `POST /clips/drafts` answers once it is ready to play, and a stream
that cannot be clipped just now is a refusal and leaves no draft: `warming_up` while the recording
starts (`fixtures/refusal-clip-warming-up.json`), `recording_failed` when it failed or cannot be held
(`fixtures/refusal-clip-recording-failed.json`). Drafts are held by the server that made them and go
when the plugin restarts.

All of these are for linked people, and the last, of those, for the stream's own streamer and for
system admins:

| Read | Notes |
| --- | --- |
| `POST /clips/drafts` `{"handle", "source"}` | Takes a draft: `live` ends at the moment of the request, `tail` where the stream stopped. `201` with the draft. For the stream's own streamer, or for somebody watching it, or watching when it stopped. 5 in 10 minutes, and 3 drafts a person at once. |
| `GET /clips/drafts` | `{drafts}`, the reader's own, newest first. One that was published stays on the list for ten minutes more, so that a client that missed the answer finds its clip, and, as soon as the server knows, the answer's `sharedTo` or `notShared`. |
| `GET /clips/draft/video?id=` | The draft's video, loaded as video (`HEAD` and ranges too). For its owner alone. |
| `PUT /clips/draft/thumb?id=` | A picture for it, chosen from its video: a WebP, where the server [takes it](#pictures), or a JPEG, of at most 200 KB that is not all black. `{ok: true}`. |
| `POST /clips/draft/publish?id=` `{"title", "inMs", "outMs"}` | Publishes the part from `inMs` to `outMs` of the draft, at least 5 seconds. The title may be empty, is cut to 80 characters, and loses the reader's own token and keys if they are in it. `201` with the clip. While `clips.shareNew` is `true` the server then shares it in the main chat itself, as the reader, as `POST /clips/share` would, so a client need not. The answer then carries `sharedTo`, `{postId, channelId, channelName}` and, for somebody in several teams, `teamName`; or `notShared`, `true`, when it could not be posted (the reader may not post there, say), which never fails the publish. A clip has neither anywhere else. Asked again for a draft already published, `200` with the same clip, or `410 clip_gone` once that has gone. 10 an hour. |
| `DELETE /clips/draft?id=` | Throws a draft away. `{ok: true}`, also a second time. |
| `DELETE /clips/clip?id=` | Takes a clip down: its clipper, a linked system admin, or the streamer of that stream. `{ok: true}`, also when it had gone. |
| `POST /clips/report?id=` | Reports a clip to the admins. `{ok: true}`, also a second time, which changes nothing. Not for one's own clip. |
| `PUT /clips/picture?id=` | A picture for a clip that has none, as for a draft: its clipper or a linked system admin. `{ok: true}`, also when it has one by now, which it keeps. |
| `PUT /clips/streamer` `{"allow"}` or `{"downloads"}`, one of the two, `true` or `false` | The reader's word on their own stream: whether it can be clipped, or whether its clips can be downloaded. `{allowed}` or `{downloads}`. Turning clipping off removes what is held of the stream and every draft of it at once. Clips already published stay. |
| `POST /clips/wipe?handle=` | Removes what is held of a stream and every draft of it. `{ok, draftsRemoved}`. Published clips stay. |

The codes these answer, beyond `locked`, `watch_only`, `bad_request`, `rate_limited` and `store`:

| Code | Status | Means |
| --- | --- | --- |
| `clips_off`, `storage_unavailable` | 403, 503 | Clips are off. There is nowhere to keep them. |
| `blocked` | 403 | An admin has stopped the reader making clips. |
| `not_live`, `tail_gone` | 404, 410 | The stream is not on the air. Its last stretch is no longer held. |
| `streamer_off`, `not_watching` | 403 | Its streamer does not allow it. The reader is not watching it. |
| `warming_up` | 409 | The recording is starting. Worth trying again in a moment. |
| `recording_failed` | 503 | The recording failed, or there is no room for it. |
| `not_clippable` | 409 | This stream cannot be clipped. |
| `busy` | 503 | The server is cutting other clips. Worth trying again in a moment. |
| `draft_cap`, `clip_cap` | 409 | The reader has 3 drafts, or the server has 20. The reader has 30 clips, or the server has 500. |
| `storage_full`, `user_storage_full` | 507 | The server has no room. The reader has used their share. |
| `draft_gone` | 404, 410 | No such draft of the reader's. It has expired or was thrown away. |
| `draft_wiped` | 410 | The streamer removed that part of the stream. |
| `publishing` | 409 | It is being published already. |
| `bad_range`, `too_short` | 400 | The part is not inside the draft. It is under 5 seconds. |
| `duplicate` | 409 | The reader has already published most of that moment. |
| `bad_thumb` | 400, 413 | The picture is neither a still WebP nor a JPEG, is all black, is too large, or is a JPEG of more than 64 scans, which no ordinary one has. |
| `clip_gone` | 410 | The clip has expired or been deleted. |
| `not_allowed`, `forbidden` | 403 | Not this reader's to do. A bot, or somebody reporting their own clip. |
| `own_clip` | 403 | From `POST /clips/vote`: nobody votes for their own clip. |
| `cannot_post`, `share_cap` | 403, 409 | From `POST /clips/share`: the reader cannot post in that channel; it has been shared in 10 places. |

## Chatting with a stream

From 4.17.0. While somebody streams, whoever watches can write beside the picture. When the stream is
over, all of it is deleted for good, from Mattermost's database too.

The messages are posts in a private Mattermost channel that the plugin makes for that one stream, with a
random name, **no members** and no team. That is what keeps it out of everybody's channel list, search,
notifications and unread counts, in Mattermost's own apps as well, and out of the reach of a team's admins.
So a client never looks for the channel and never asks Mattermost's own API about these messages:
everything is here. Mattermost would not know them either: an `id` here is the chat's own, and not the
post's.

**Which streams have one.** A stream in the snapshot carries `"chat": true` while it does, and no `chat`
otherwise: the admin's setting is off, its streamer turned it off, or it is a Twitch stream, which has
Twitch's own. A client shows the chat with a playing stream while `chat` is there, puts it away when it
goes, and keeps nothing of it once the stream is over.

**Reading** (`fixtures/stream-chat.json`): `GET /stream-chat?handle=<the stream's>`, 60 a minute, with the
`X-Requested-With: XMLHttpRequest` of the other requests (see [what a client reads](#what-a-client-reads)):
without it the answer is `403 forbidden`, so that no address in somebody's message can ask for it.
Everybody who may watch the stream may read its chat, also without watching.

```jsonc
{
  "handle": "8f0c…",
  "room": "50ef3bdb2245314f",   // which chat this is; "" while nobody has written anything
  "moderate": false,            // whether the caller may delete anybody's message
  "lasts": 86400000,            // from 4.18.0, only where messages are deleted one by one: how long after they were sent, in ms
  "posts": [ … ]                // the latest 200, oldest first
}
```

A message has the shape of one of Mattermost's posts, so a client draws it as it draws those: `id`,
`create_at`, `update_at`, `edit_at` (`0`, or when it was changed), `user_id`, `message`, `message_source`
when `message` has its pictures going through Mattermost's image proxy, and `metadata.reactions`. Beside it
stand `username` and `who`, the writer's name to show, for a client that has not met them. Messages are
Markdown. There are no files, no threads and no link previews.

The answer has an `ETag`; sent back as `If-None-Match` it answers `304`. It stands for the answer as it
was given. So a client that changed its list since, by an event or by what it wrote itself, or that may have
missed an event while its connection was away, asks without one.

**Staying with it.** Asking is also how the server knows that somebody is looking, and only they are sent
what changes. So a client asks when the chat comes into view, **every 30 seconds** while it is there (a
`304`, nearly always), and again when its connection to Mattermost is back; nothing for 90 seconds, and the
server stops sending. What changes comes as the event `custom_ceo.villa.matty_stream_chat`, with `handle`,
`room` and one of:

- `post`, a message as JSON in a string (`fixtures/event-stream-chat.json`): a new one, or one that was
  changed or reacted to. A client has one message for each `id`, and keeps the one with the later
  `update_at`.
- `deleted`, the `id` of one that is gone.

An event for another `room` than the one in hand means a chat that ended and began again: read it anew.

On a server of several nodes, each node knows only the people who asked it. There a message may now and then
have no event, and comes with the next reading. So may one that is gone, which the next reading is without; of
one that is older than all in there it says nothing.

**Writing**: `POST /stream-chat` `{handle, message, pending_post_id?}` answers `201` with the message.
`pending_post_id` is any word of the client's own, up to 64 characters, and comes back with the message, in
the event too, so that the client knows its own. Up to 4,000 characters; ten at once, then one a second.

It is for people who are watching: somebody the stream was opened for (`POST /whep`), for as long as
Broadcast Box lists them as a viewer, and its streamer, who need not: whoever linked the stream's key, and
not whoever only has its name as their username. Anybody else is `403 not_watching`. Who opened a stream is
not known for one that was on the air before the plugin started, nor on a server of several nodes: there
whoever may watch may write.

**Changing and deleting**: `PUT /stream-chat` `{handle, id, message}`, for the caller's own, and while they
may write, answers with the message. `DELETE /stream-chat?handle=&id=` answers `{deleted}`, for the caller's
own, or anybody's where `moderate` is `true`: the stream's streamer and system admins.

**Reacting**: `POST /stream-chat/reaction` `{handle, id, emoji_name, on}` adds a reaction of the caller's
own, for somebody who may write, or takes it back, and answers with the message. These three share a meter,
30 in half a minute.

**The streamer's switch.** `streamChat` in `GET /me` is `{"on": true}` for somebody linked, while the
setting is on, and not there otherwise: a client shows the switch when it is. `PUT /me/stream-chat`
`{"on": false}` turns the chat off for all of the caller's streams, this one and later ones, until they turn
it on again. It is on to begin with. The chat goes out of sight at once; what was written comes back with it
if it is turned on again before the stream is over.

**The end.** A stream is over when Broadcast Box has not listed it for three minutes, so a connection that
drops and comes back finds the chat as it was. A 24/7 channel's chat is over when nobody has watched it for
as long. Where the list is read less often than every 15 seconds, it takes as much longer. The plugin being
updated or switched off in between changes nothing about it: a stream that went on has its chat, and another
one does not get it. Only a 24/7 channel's does not outlast an hour of that, unless its messages go one by one.

**One by one.** From 4.18.0 an admin can have each message in a 24/7 channel's chat deleted 24 hours after it was
sent instead (`fixtures/stream-chat-lasts.json`). `lasts` is there for as long as that is so, whether anybody has
written yet or not. From then on the answers are without the message, changing it or reacting to it is `404
gone`, and within about a minute comes the same `deleted` as for any other, or later where the list is read less
often than that. The chat goes on in the same `room`, also while nobody watches, the channel is off the air or
the plugin is off, and is over only once the last of its messages has gone there. So a client needs little for
it: the words of an empty chat, which say how long a message stays instead of that it goes when the stream
ends; the day above each day's first message, as there are two most of the time; and, where it keeps messages
from before the oldest one in an answer, to let go of those that were sent `lasts` or longer before the newest
in that answer, in case it was not told.

## The soundboard

Short sounds that people add and play into the Mumble channel they are in, through the plugin's own
Mumble user. `snapshot.soundboard` is `{v}`, only while the soundboard is on and connected to
Mumble; `v` moves whenever the board does. Everything here is for linked people but removing one's own
sounds, which anybody may do, also while the soundboard is off. A client with no soundboard needs
none of it.

**`GET /sounds`** (`fixtures/sounds.json`) is the board for this reader. Read it when the board is
opened, and again when `v` moves, when the reader joins, leaves or mutes, and after a refusal.

```jsonc
{
  "voice": { "in": true, "channel": "Lounge", "can": true, "why": "" },   // the reader in Mumble
  "bot": { "ok": true },             // the plugin's own Mumble user is there to play them
  "cooldownUntil": 0,                // when this reader may play again, in ms
  "busyUntil": 0,                    // when the next sound may start, in ms
  "now": 1790000000000,              // the server's clock as it answered, in ms (from 4.13.0)
  "v": "bae69a016cd4",               // the board's version, as in the snapshot
  "blocked": true,                   // or absent: an admin has turned the soundboard off for this reader
  "sounds": [ { "id": "…", "name": "Doorbell", "emoji": { "kind": "system", "name": "bell", "unified": "1f514" }, "ms": 260, "owner": "Dave", "mine": true } ],
  "limits": { "maxMs": 6000, "perPerson": 16, "total": 120, "name": 16, "left": 15, "cooldownMs": 10000 }
}
```

- `voice.can` is whether the reader can play now, and `voice.why` the code that says why not: one of
  `not_in_voice`, `two_sessions`, `muted`, `deafened`, `suppressed`, `not_registered`,
  `bot_offline` or `bot_cannot`, as in the table below.
- **Not in Mumble, there is no board**: `sounds` is `null` and `limits` is absent
  (`fixtures/sounds-not-in-voice.json`). An empty board is `[]`.
- `emoji` is `{kind, name, unified?, id?}`: `system` with its code points, or `custom`, one of this
  server's own, with its id. `owner` is the name of whoever added the sound.
- `limits.left` is how many more the reader may add. `limits.cooldownMs` is the wait after one's own
  sound, 1,000 to 120,000 as the admins set it (never under 3,000 up to 4.12.0).
- **Every time is by the server's clock**, and `now` is that clock as the answer was written: count from
  it (`cooldownUntil - now` from when the answer came), never from the device's own clock, which may be
  seconds off. Without `now` (4.12.0 and older) the `Date` header is the nearest there is, to a second,
  and for an answer to a press `startedAt`, which is a few milliseconds before it. Answers and events
  can overtake each other: of two words on the same thing, the one with the later `now` counts.

| Read | For | Notes |
| --- | --- | --- |
| `POST /sounds/play?id=` | linked, in Mumble, 90 a minute (30 up to 4.12.0) | Plays a sound in the reader's channel. `{startedAt, endsAt, cooldownUntil, channel, now}`, `now` as above. A person who mutes, deafens, leaves or moves while it plays stops it. |
| `POST /sounds` `{"name", "emoji": {"kind", "name"}, "packets"}` | linked, in Mumble, 20 an hour | Adds one. `201 {id}`. `packets` is base64 of the sound, below. |
| `POST /sounds/edit?id=` `{"name"?, "emoji"?}` | its owner, in Mumble, 30 a minute | A new name, a new emoji, or both. `{ok: true}`. |
| `POST /sounds/remove?id=` | its owner, whatever their access, 30 a minute | `{ok: true}`. |
| `POST /sounds/remove-mine` | anybody signed in, the same meter | Removes every sound of the reader's. `{deleted}`, how many. |
| `GET /sounds/audio?id=` | its owner, 60 a minute | One's own sound, to hear it alone: `application/octet-stream`, as `packets` below. It needs `X-Requested-With`, since it is asked for and not loaded. |

A sound is Opus, one channel, in frames of 20 ms, 13 to 301 of them, each at most 128 bytes. They are
written as the number of frames in two bytes, the higher first, and then, for each frame, its length
in two bytes and the frame. All of it is at most 40,000 bytes, and the whole request at most 80 KiB.
The server decodes it and refuses one that is silent or too loud.

The `sound` event tells everybody in voice when the next sound may start (`busyUntil`), and names no
sound and no person. It comes as a sound starts and again as it ends, 250 ms of quiet included, with
`now` as above. `cooldownUntil` is until when the reader waits, 0 when they don't, as on the board: so
a sound they play on one device is a wait on all of theirs, with nothing to ask for. One that comes
while the reader's own sound plays, with a `busyUntil` well before that sound's end, says that it was
stopped early: it ended 250 ms before `busyUntil`, and the wait counts from there. Up to 4.12.0 the
event has `busyUntil` alone.

| Code | Status | Means |
| --- | --- | --- |
| `off` | 404 | The soundboard is off. |
| `blocked` | 403 | An admin has turned it off for the reader. |
| `not_in_voice`, `muted`, `deafened`, `suppressed`, `not_registered` | 403 | Not in Mumble; muted there; deafened there; not allowed to speak in that channel; not a registered Mumble name. |
| `two_sessions`, `moved` | 409 | In Mumble twice. Moved channel just as they pressed. |
| `bot_offline`, `bot_cannot` | 503 | The plugin's own Mumble user is not connected. It may not speak there. |
| `cooldown`, `busy`, `too_many` | 429, 409, 429 | The reader played one a moment ago. Another is playing. The whole server has played as many this minute as it may: 8, or as many as one person could with the wait that is set, when that is more (60 at a second). `retryAfterMs` is there when it is known. |
| `gone`, `not_yours` | 410, 403 | The sound has been deleted. Somebody else added it. |
| `bad_name`, `bad_emoji`, `bad_sound`, `too_loud`, `silent` | 400 | What was sent cannot be added, and the sentence says why. |
| `yours_full`, `full` | 409 | The reader has 16. The board has 120. |

## Plugin updates

An addition to revision 4, from 4.4.0: `update` in a system admin's `GET /access`, `updateAlert`
in their `GET /me`, and `POST /admin/update/bundle`, the checked bundle a system admin's client
installs. A client that does not read them loses nothing.

`update` is `{version, url, install}` (`fixtures/access-update.json`) and `updateAlert` is
`{version, url}`. Each is there only while the server's **Look for updates** setting is on and a
release newer than the one running is known; for everybody else, and otherwise, it is left out.
`version` is the newer release, `N.N.N`; `url` is its page, which the server builds itself and on a
release is always `https://github.com/vvilla-01/matty-plugin/releases/tag/v<version>`; `install`,
always written, is whether a bundle of it can be had from this server (below). A client shows it to
the admin, says "Matty Plugin <version> is available" or the like, and opens the page only when the
address is a release's page there; anything else it shows as text. Both are read from the server's
memory: asking costs no store read. The `version` of `GET /access` and `GET /me` is the version
running.

`POST /admin/update/bundle`, for system admins (`403` otherwise), is the newer release the last
look found: downloaded from GitHub by the server, unpacked, checked against Matty's two
certificates exactly (every file listed, none added, the version and platform asked for) and packed
again from what was checked. It answers `200` with `Content-Type: application/gzip`,
`Content-Disposition: attachment; filename="ceo.villa.matty-<version>-<platform>.tar.gz"`,
`Content-Length`, `Cache-Control: no-store`, `X-Matty-Update-Version: <version>` and the archive.
A client uploads nothing but a `200` with a body of at least one byte whose
`X-Matty-Update-Version` is `N.N.N` and is the version it offered: another version means a newer
one was found meanwhile, and the client reads the offer again. The client uploads exactly those bytes to the same server's `POST /api/v4/plugins` (multipart,
`plugin` the file, `force` `true`) with the admin's own session, and then reads `GET /access` until
`version` is the new one. The plugin never installs anything itself. Refusals, in this order, each
with a sentence to show as it is:

| Status and code | When |
| --- | --- |
| `409 conflict` | **Look for updates** is off. |
| `409 conflict` | No newer version is known. |
| `409 conflict` | It cannot be installed from here: this plugin is not a signed release, the release has no bundle for this server's platform, or Mattermost does not take plugin uploads (**Enable Plugins** and **Enable Plugin Uploads** on, **Require Plugin Signature** off). The first that holds is said. |
| `429 rate_limited`, with `retryAfterMs` | A bundle was asked for less than a minute ago anywhere on the server (`retryAfterMs` is what is left of that minute, at least 1000; a bundle that failed still counts), or one is being prepared on this node. |
| `503 store` | The store did not answer. |
| `503 stopping` | The plugin stopped while it got the bundle: "The plugin stopped while it got the bundle. Try again once it is back." Never an empty `200`. |
| `502 unreachable` | The download or the check failed; the sentence is one of a fixed set and holds no word of the download. |

`GET /admin/update` and `POST /admin/update/check` are the System Console card's, and Matty's
Admin page reads the status and asks **Check now** too (`fixtures/admin-update.json`): whether the setting is on (`enabled`), the running version, this
server's `platform` (such as `linux-amd64`, always there), the newest release seen and its page, when it last looked, the last trouble (`trouble` and `troubleAt`, left out from the next look that works or the next bundle handed out), and, while a newer one is
known, `install` (`{"ready": true}`, or `{"ready": false, "missing": [...]}` with every reason that
holds, in order: `unsigned`, `asset`, `uploads`) and `inVoice`, how many phones are in voice through
the plugin on that node (left out when none). `POST /admin/update/check` looks now: `409 conflict`
while the setting is off, `429 rate_limited` within a minute of the last look anybody asked for
(`retryAfterMs` is what is left of that minute, at least 1000),
`503 store` when the store did not answer. Both are for system admins alone.

## The settings page

An addition to revision 4, from 4.10.0: the plugin's settings for a client that is not the System
Console, such as Matty Plasma's admin page. Both routes are for system admins (`403` otherwise) and
ask nothing about the lock. An older plugin answers `404`.

**`GET /admin/settings/form`** (`fixtures/admin-settings-form.json`) is `{revision, sections}`, the
sections and settings in the System Console's order and words. A setting is `{key, name, type, help,
placeholder, options, value}`, where `type` says what `value` is:

| `type` | `value` |
| --- | --- |
| `text`, `longtext` | Text, on one line or on several. |
| `number` | A whole number. |
| `bool` | `true` or `false`. |
| `dropdown` | One of `options`, each `{name, value}`. A value that is none of them was never chosen. |
| `minimum` | `""` for none, `latest`, or a version such as `0.1.32`. |
| `test` | None: it is a button. From 4.14.0, see below. |

A client leaves out a setting whose `type` it does not know. `help` is the System Console's Markdown.
A `secret` setting never carries its value: `set` says whether one is saved. `console` names what a
section has in the System Console alone, the birthday list among it.

**`PUT /admin/settings/form`** takes `{revision, changes, confirm}`: the `revision` the change was
made from, and in `changes` only the settings changed, by `key`. A secret is sent to replace it and
`""` removes it. All of the changes are saved or none is. The answer is `{ok, changed, adjusted,
warning, form}`: `adjusted` names settings kept as something else than was sent, a number past its
limit for one, and `form` is the settings as they are now, to go on from.

- **`409 conflict`**: the settings were changed meanwhile. Read them again and make the change to
  those.
- **`409 confirm`** (`fixtures/refusal-settings-confirm.json`): `warnings` says who the change would
  shut out, the Matty that asks or everybody in a browser. Show them, and send the same change with
  `confirm: true` once the admin agrees. The System Console opens after either.
- **`400 bad_setting`**: `setting` is the key of the one that cannot hold what was sent.

**A `test`** tries the settings of its section out as they are on the client's page, saved or not. It is named
for what pressing it does. Its `route`, such as `/admin/ntfy/test`, goes after `/plugins/ceo.villa.matty/api/v1`
like every other here, and always begins with `/admin/`: do not send to any other. Send a `POST` there with
`{changes}`, the section's settings not saved yet, as the `PUT` takes them; nothing is saved. The answer
(`fixtures/admin-ntfy-test.json`) has `done`, what worked, `failed`, what did not, or both, each to show as it
is. A refusal says in `error` why nothing could be tried. It is no setting: a `PUT` with its key is a
`bad_setting`. There is one for [ntfy](#notices-to-ntfy), and from 4.15.0 one for Broadcast Box's admin
token, `/admin/publish-keys/test`.

## For system admins

The System Console's cards are drawn from these, and a client's own admin pages may be too. They
belong to revision 4 like everything else here, and were all there before 4.10.0. Each asks for a
system admin itself and never for a link, so all of them work while the reader's own panel is
locked, and all answer anybody else `403 forbidden`. Refusals are as in "A refusal"; `error` says
what to do, and is shown as it is sent. Where no code is named below, `code` is the word for the
status. Banners, looks, plugin updates, the app check, push, voice and the settings page have their
own places above and below.

Every `GET` under `/admin/` is answered only to a request with `X-Requested-With`, as a client's own
requests are, and is `403 forbidden` without it. A client asks for the two files the same way, `GET
/admin/levels/export` and `GET /admin/history/runs`. Only `GET /admin/clips/video` and `GET
/admin/clips/thumb` are loaded and not asked for, and need no such header.

A client asks before it does what cannot be taken back: a reset, a removal, a block that also
disconnects somebody, or Delete all.

Times are in ms unless it says otherwise. `userId`, and `by` where nothing else is said, is a
Mattermost user id.

### Who may watch

| Read | Answers |
| --- | --- |
| `GET /admin/let-in` | `{people, count, max, problem, readOnly}`. Each of `people` is `{userId, username, name, at, byUsername, state}`: `name` is `""` when it would only repeat the username, `at` when they were let in, `byUsername` by whom, and `state` `active`, `deactivated` or `gone`. `max` is 500. `problem` is `""` or what is wrong with the list, and with `readOnly` it cannot be changed from here. |
| `POST /admin/let-in` `{"username"}` | Lets somebody in to watch; an `@` in front is fine. `{ok, added, linked}`: `added` is `false` when they were on the list already, and `linked` says that they have linked a stream and need no letting in. `400` `bad_request`, `bot` or `deactivated`, `404 no_user`, `409 list_full`, `503` `newer`, `busy` or `store`. |
| `DELETE /admin/let-in?userId=` | Takes somebody off the list. `{ok, removed}`. |
| `POST /admin/unlink` `{"username"}` | Unlinks somebody's stream for them. `{ok, wasLinked, letIn, member}`, where the last two say whether they can still watch, and whether as a member. From 4.15.0, on a server that [makes bearer tokens](#setting-up-streaming), also `blocked: true`: they can't set up streaming again until an admin allows it; `made`, whether the token of their stream was made here, and the admin token is still entered; and `replaced`, whether that token is worth nothing already. With `made` and not `replaced`, Broadcast Box did not answer, and it is tried again every minute. Without `made`, a token they had linked still works on Broadcast Box, so it has to be removed there. `400 bad_request`, `404 no_user`, `503 store`. |
| `GET /admin/publish-keys` | From 4.15.0. `{on, made, blocked, people}` (`fixtures/admin-publish-keys.json`): whether this server makes bearer tokens, how many it looks after, and whom an admin unlinked and has not allowed again, each `{userId, username, name, at, byUsername, state}` as in the let-in list. From 4.16.0 also `people`, everybody who has linked a stream or had one made here, by username, and nobody while `on` is `false`: see below. |
| `DELETE /admin/publish-keys?userId=` | Allows somebody to set up streaming again. `{ok, allowed}`. |
| `POST /admin/publish-keys/take-over` `{"userId"}` or `{"all": true}` | From 4.16.0. Takes over somebody's stream that was set up by hand, or every one whose `canTake` is `true` and whose `ends` is `""`. `{ok, taken, failed}` (`fixtures/admin-publish-keys-taken.json`): how many of those asked for were taken over, and who was not, each `{userId, username, error}` with a sentence to show. One asked for by `userId` that was taken over already counts as taken. |
| `POST /admin/publish-keys/reset` `{"userId"}` | From 4.16.0. Another bearer token for somebody whose token is looked after here. The old one stops working. `{ok, told}`, never with a token: `told` is whether `publishKey` tells them `replaced` now. It is `false` for somebody who unlinked the stream themselves, whom it tells once they have set up streaming again, and a client says so. `409` `not_made` when it was set up by hand (`fixtures/refusal-publish-key-reset.json`), `blocked` or `guest`. `409 gone`, and most often `502 unreachable`, when Broadcast Box did not do it: it is tried again every minute then, and the sentence says so. |

Each of `people` in `GET /admin/publish-keys` is `{userId, username, name, state, streamKey, made, canTake,
canReset, why, ends}`. `streamKey` is the stream's name on Broadcast Box. `made` says that its bearer token is
looked after here: its owner can look at it, and it is replaced when their password changes. `canTake` and
`canReset` say which of the two buttons to offer, and a client offers by these alone. `why` is `""`, or a
sentence on why a stream set up by hand can't be taken over: a 24/7 stream key, a name with an
underscore, a guest's. `ends` is `""`, or the name of another stream of theirs that is looked after here and that
taking this one over ends: its token stops working. A client names it before it asks, and counts nobody with one for
taking over all. No answer here holds a token. Both routes answer `503 off` while no admin token is
entered, `503` `busy` or `store`, `502 unreachable`, and `400 bad_request`. A client asks before either: a take-over
can't be undone from here, though nothing changes for the stream itself, and a reset ends
the token in it.

### Chat levels

`GET /admin/levels` is `{enabled, people, xp, messages, top, message?}`: how many people have XP, how
much there is, how many messages earned it, and the ten with the most, as `chat` in `GET /boards`.
`POST /admin/levels` changes something and answers the same, with a sentence in `message` that says
what was done:

| Body | Does |
| --- | --- |
| `{"action": "set", "username", "xp"}` | Gives somebody exactly that much XP, a whole number from 0 to 1,000,000,000. |
| `{"action": "reset", "username"}` | Takes all of somebody's XP. |
| `{"action": "resetAll"}` | Takes everybody's. |

`400` for another action or an `xp` it cannot be, `404` for a username nobody has, `503 store`.
`GET /admin/levels/export` is the whole list as a file, `matty-levels.json`, and `POST
/admin/levels/import` takes such a file back, up to 4 MiB: each person keeps the larger of the two
numbers, or, with `"mode": "replace"` beside the rest, the list becomes the file's.

### Reported clips, and the rest of Clips

`GET /admin/clips` is everything about clips on this server:

| Field | What it is |
| --- | --- |
| `clips` | Every clip, as `fixtures/clip.json`, each with `reports`, how many people reported it: the most reported first, then the newest. |
| `people` | `{userId, username, displayName, clips, bytes, upvotes, banked}` for each person with clips. `banked` upvotes are from clips that have gone. |
| `blocked` | `{userId, username, displayName, blockedAt, by}` for each person who may not make clips. |
| `recorders` | `{handle, title, state, heldSeconds, bitrate, truncated, reason}` for each stream. `state` is as `streams[].clip`, and `reason` says why when it is not recording. |
| `tails`, `drafts` | The tails, as `clipTails` in the snapshot, and how many drafts there are. |
| `problem`, `halted` | `""`, or a sentence: why clips cannot be kept, and why nothing about them is being changed. |
| `root`, `usedBytes`, `limitBytes`, `shareBytes`, `freeBytes`, `totalBytes`, `ringBytes` | Where clips are kept, what they take, the most they may take and the most one person's may, the disk's free and whole size, and what the recordings hold. |
| `retention` | `{days, pendingRemovals, removalAt?}`: how long clips are kept, and how many go, and by when, because that was made shorter. |
| `bestClipper` | As in `GET /boards`, or `null`. |

| Read | Does |
| --- | --- |
| `DELETE /admin/clips/clip?id=` | Takes a clip down. `{ok: true}`, also when it had gone. |
| `DELETE /admin/clips/reports?id=` | Keeps a reported clip: its reports are cleared. `{ok: true}`. |
| `GET /admin/clips/video?id=`, `GET /admin/clips/thumb?id=&v=` | The clip's video (`HEAD` and ranges too) and its picture, loaded as such, for an admin who is not linked. |
| `DELETE /admin/clips/thumb?id=` | Removes its picture. The clip stays, without one. |
| `POST /admin/clips/block` `{"userId"}`, `DELETE /admin/clips/block?userId=` | Stops somebody making clips, with their drafts removed (`{ok, draftsRemoved}`), and lets them again (`{ok: true}`). Their clips stay. |
| `POST /admin/clips/reset-score` `{"userId"}` | Starts somebody's score for Best Clipper again from nothing. `{ok: true}`. |
| `POST /admin/clips/wipe?handle=` | As `POST /clips/wipe`, for any stream. |

Changes are 30 a minute together, and the codes are those under [clips](#clips). `clipsAlert` in
`GET /me` says how many clips are reported, so that a client knows when to look.

### Announcements

Messages the plugin's bot posts on a schedule, or when an admin says. `docs/announcements.md` says
what each part does.

`GET /admin/announcements` is `{on, zone, announcements}`: whether **Post announcements** is on, and
the admin's own time zone, to begin a new one with. An announcement is

```jsonc
{
  "id": "…", "name": "Game night", "paused": false,
  "channels": ["<channel id>"],                        // at most 20
  "message": "Tonight at eight.",
  "card": { "color"?, "pretext"?, "authorName"?, "authorIcon"?, "authorLink"?, "title"?, "titleLink"?,
            "text"?, "fields"?: [ { "title", "value", "short"? } ], "image"?, "thumb"?, "footer"?,
            "footerIcon"? },
  "notify": "",                                        // "", "here" or "channel"
  "schedule": { "kind": "weekly",                      // once, days, weekly or monthly
                "zone": "Europe/Rome", "date": "2026-12-01", "time": "20:00",
                "every"?: 2,                           // days: how many days apart, 1 to 365
                "weekdays"?: [2, 4],                   // weekly: 0 is Sunday
                "end"?: "2027-06-30" },
  "removePrevious": false, "pinNewest": false,
  "ntfy"?: true,                                       // it also goes to ntfy
  // the server's own: what a client sends in these is not used, nor what it sends in "paused"
  "dueFrom": 1790942400000, "madeBy"?, "madeAt"?, "changedBy"?, "changedAt"?,
  "readyMade"?: true,                                  // came with the plugin, and nobody has changed it yet
  "next"?, "finished"?, "last"?, "channelNames": { "<channel id>": "Team / Channel" }
}
```

A `monthly` one posts on the weekday of the month that `date` is: the first Saturday of every month for
2027-02-06. For a fifth one, such as Friday 2027-01-29, that is the last of the month.

`next` is when it posts next, `finished` that it never will again, and `last` its newest copy. A `PUT`
without `ntfy` leaves that as it is, and with `false` takes it away; the list says `"ntfy": true` beside `on`
while **Send notices to ntfy** is on.

| Read | Does |
| --- | --- |
| `POST /admin/announcements` `{"announcement"}` | Makes one. `{announcement, warnings}`: `warnings` are sentences to show, and it is saved all the same. At most 100. |
| `PUT /admin/announcements` `{"announcement", "editLast"?}` | Changes the one with that `id`. With `editLast`, the copies of its last posting change too, and `edited` says how many did. |
| `DELETE /admin/announcements?id=` | Deletes it. `{ok: true}`. Its copies stay posted. |
| `POST /admin/announcements/pause` `{"id", "paused"}` | Stops it or starts it again. Answers as a change does. |
| `POST /admin/announcements/test` `{"announcement"}` | Sends it to the admin alone, in their messages with the bot, saved or not. `{ok, warnings}`. 10 a minute. |
| `POST /admin/announcements/now` `{"id"}` | Posts it now. `{copies}`. `409` while **Post announcements** is off. |
| `GET /admin/announcements/history?id=` | `{copies, channelNames}`, its last 50, newest first. A copy is `{at, for?, how?, state, channel?, post?, note?, edited?, pinned?}`: when it was posted, the time it was due, `scheduled`, `late` or `now`, and `posted`, `failed`, `missed` or `removed`, with `note` saying why. `claimed` is one being posted now. |
| `POST /admin/announcements/image` | A picture for a card as the body: PNG, JPEG, GIF or WebP, at most 2 MB. `{url}`, for the card's `image`, `thumb` or an icon. |
| `GET /admin/announcements/channels?q=` | Channels to post in, by words of the name or `team/channel`. `{channels: [{id, name, private?}], note?}`, at most 20. |

`400` says in `error` what about it cannot be saved, `404` is one that is not there, `409` what cannot
be done now, and `503` the store or the bot.

### History cleanup

Old messages deleted by night, once an admin has counted what would go and confirmed it.
`docs/history.md` says what it deletes and what it keeps. None of these routes deletes anything. What
is deleted is decided in the settings, and only the nightly run deletes.

`GET /admin/history` is the whole state:

| Field | What it is |
| --- | --- |
| `on`, `paused`, `now` | The setting is on. An admin has paused it. The server's clock. |
| `databaseProblem?`, `lineProblem?` | Why it cannot work here: the database, or a line of the channel list. |
| `values` | The settings: `{days, scope, channels: [{line, id}], dms, keepPinnedThreads, files}`, with `scope` `all`, `listed` or `except`, and `files` `remove` or `keep`. |
| `filesLocal` | Mattermost keeps its files on its own disk, the only place files are removed from. |
| `hour`, `zone`, `zoneKnown` | When it runs, and where that hour is counted. |
| `count?` | The last count: `{state, by, startedAt, endedAt?, values, tally?, error?}`, with `state` `counting`, `done` or `failed`. `countMatches` says whether it was made with the settings as they are now. |
| `confirmation?`, `voided?` | `{values, by, byName, at, countAt, messages}`: who confirmed which count. `{reason, at}`: why the last confirmation no longer holds. |
| `nextRun?`, `running?`, `runs` | When it next runs, the run under way, and the last ten: `{night, start, end, confirmedBy, confirmedAt?, values, tally, finished, stopped?, notStarted?, errors?}`. |

A `tally` is `{messages, replies, files, fileBytes, filesKept?, keptPinned, keptNewer, keptChanged?,
archived, archivedMessages, channelCount, channels: [{id, name, messages}]}`: how many messages go or
went, replies among them, their files and the size of those, what stays and why, the archived
channels left alone, and up to 50 of the channels. Direct and group messages are one line that names
nobody.

| Read | Does |
| --- | --- |
| `POST /admin/history/count` | Starts a count. `202` with the state; read it again until `count.state` is no longer `counting`. `409` while it is off, cannot work here, or is counting already. |
| `POST /admin/history/confirm` `{"startedAt"}` | Confirms the count that started then, which lets the nightly run delete. Show the admin the count first, and ask. `409` when that is not the last count, it is not done, it is more than a day old or dated more than a day ahead of the server's clock, or the settings changed since. |
| `POST /admin/history/pause` `{"paused"}` | Pauses it or lets it go on. |
| `GET /admin/history/runs` | Every run on record, as a file, `matty-history-runs.json`. |

### Database cleanup

Messages marked deleted, removed from Mattermost's database for good by night. `docs/database-cleanup.md`
says which go and which never do. `GET /admin/purge` only reads: the settings decide, and the nightly run
does it. It is answered with the settings as saved, also while `on` is `false`.

| Field | What it is |
| --- | --- |
| `on`, `days`, `now` | The setting is on. For how many days deleted messages are kept. The server's clock. |
| `problem?`, `unread?` | Why it cannot work here, and why what waits could not be read just now, which says nothing of what the server does. Sentences. |
| `files`, `filesLocal`, `filesRefused?` | History cleanup's setting for files, `remove` or `keep`; whether Mattermost keeps its files on its own disk, the only place files are removed from; and whether the plugin could not write there when it last looked, or Mattermost uses another directory until it is restarted, so that files stay. |
| `nextRun?`, `firstWait`, `running?` | When the next run may start (while off, if it were switched on now), whether that is after the first day's wait, and when the run under way started. |
| `deleted`, `due`, `kept`, `pinned` | How many messages are marked deleted in the database, how many of them the next run removes, and how many it leaves alone: for a pinned message, `pinned` of them pinned themselves, for one under review, or for a reply under them that still stands. |
| `runs` | The last ten, newest first: `{start, end, days, filesToo, messages, replies, versions, leftovers, records, files, bytes, kept, pinned, finished, stopped?, failed?, errors?}`. `replies` are among the `messages`; `versions` are older versions of edited messages; `leftovers` rows about messages removed before; `records` file records in the database, `files` files taken off the disk, and `bytes` what that freed. |

### Inactive accounts

Accounts nobody has used: their passwords erased after a number of days, and deactivated after more. Their
owners are warned some days before each, in a direct message from the plugin's bot.
`docs/inactive.md` says what counts as using one. `GET /admin/inactive` only reads: the settings
decide, and the server does it. It is answered with the settings as saved, also while `on` is `false`.

| Field | What it is |
| --- | --- |
| `on`, `now` | The setting is on. The server's clock. |
| `passwordDays`, `days`, `daysSet?` | After how many days without use an account's password is erased, and after how many it is deactivated, never fewer. `daysSet` is what the setting says of the latter when that is fewer. |
| `warnDays`, `mailOff?` | How many days before either the owner is warned, `0` for not at all, and why Mattermost sends no emails about messages, so that somebody who stays away learns of the warning only on a phone that is still signed in: `notifications`, its switch for them is off, or `server`, it has no mail server. |
| `problem?`, `unread?` | Why it cannot work here, and why this could not be read just now, which says nothing of what the server does. Sentences. With either, only `log` is filled in below. |
| `startsAt?` | When the first account may be touched or its owner warned, while that is still to come: a day after it was switched on, the days were lowered, the warnings were switched off or somebody was taken off the list. |
| `lookedAt?` | When the server last looked, while it is on and that is more than two hours ago. It should look every half hour. |
| `accounts`, `admins`, `kept`, `ldap` | How many accounts may be deactivated, and how many are left alone as system admins, as named on the list and because LDAP decides over them. |
| `renamed`, `unknown` | `{from, to}` of each account on the list whose username is another by now, and names on the list that no active account has. |
| `programs`, `programNames` | How many would be due, but are left alone because they have an access token that works or a connected app, and the first ten usernames. |
| `due`, `passwordsDue`, `warningsDue`, `atOnce` | How many are deactivated at the first look that touches anybody (while off, the one a day from now), how many only have their password erased then, how many of the others have their owner warned then, and the most accounts that one look touches. |
| `next` | The accounts that come first, among them everybody who is due or has been warned, up to 200: `{userId, username, last, passwordAt?, reset?, at, warnedAt?, warnAt?, warnFailed?}`, with when it was last used, when its password is erased, while it has one here, or that this was done, and when it is deactivated, if it is not used before then. `warnedAt` is when its owner was warned of what comes next. Without it, `warnAt` is when they are, and `warnFailed` that it was tried and did not work. |
| `log` | The last ten that were deactivated, the last ten whose password was erased, and every one for which that did not work and still is to be done, newest first: `{at, userId, username, last, days, passwordOnly?, password, error?}`. `passwordOnly` says that it was not to be deactivated yet, `password` that it had one here, which was erased, and `error` why what was to be done was not. |

### Notices to ntfy

What the server tells its admins through the ntfy server they entered. `docs/ntfy.md` says what is told and
what is kept. The settings decide where to; these routes show how it stands and send by hand. `GET
/admin/ntfy` answers with the settings as saved:

| Field | What it is |
| --- | --- |
| `on`, `now` | The setting is on. The server's clock. |
| `problem?`, `adminsProblem?`, `announceProblem?` | What in the settings or the token file keeps every notice from going out, or only those for the admins' topic, or for the announcements'. A sentence. |
| `host?`, `plain?` | The ntfy server's host and port, and that the token travels to it unencrypted. |
| `signIn` | `file`, `token`, `password` or `none`: what the plugin signs in to ntfy with. Never the secret itself. |
| `topic`, `announceTopic` | Where the admins' notices go, and where announcements do. |
| `sentAt?`, `trouble?`, `adminsTrouble?`, `announceTrouble?` | When ntfy last took one that went the way the saved settings say: a test of others, or while ntfy is off, is only in `log`. `{since, at, words, told}` while none that waits gets through, or none for the one topic: since when, the last try, why, and whether the bot has told the system admins. |
| `waiting` | `{id, kind, title, at}` of each that is still to go out. |
| `log` | The last 30 that are done with, newest first: `{id, kind, server?, topic?, title, priority?, at, due?, error?, by?, byName?, back?}`. `server` is the ntfy server that took it, as `host` has it, and only that one can take it back; `due` is when ntfy sends it, for one with a time; `error` why it was given up; `by` and `byName` who wrote it; `back` when it was taken back. |

`kind` is `updates`, `trouble`, `cleanup`, `inactive`, `starts`, `announcement`, `test` or `admin`. Show one
you do not know as it is.

| Read | Does |
| --- | --- |
| `POST /admin/ntfy/test` `{"changes"?}` | Sends a test to each topic now, whether ntfy is on or not. `{results: [{topic?, error?}], done?, failed?}`, without `topic` for one that is not set up; `done` and `failed` are the same in words. `changes`, `done` and `failed` are from 4.14.0: settings of the ntfy section that are not saved yet, by `key`, which the test uses in place of the saved ones. Before that it was `409` while ntfy is off. |
| `POST /admin/ntfy/send` `{"id"?, "title"?, "message"?, "topic"?, "priority"?, "tags"?, "click"?, "icon"?, "attach"?, "filename"?, "actions"?, "at"?, "email"?, "call"?, "notKept"?, "noFirebase"?}` | Sends a notice now. `{id}`. It needs a title or a message, in Markdown; `topic` is the admins' own when left out; `at` is a time from 10 seconds to 3 days ahead, not together with `email`, `call` or `notKept`; `id` is 26 letters and digits of your own making, the same when you send the same notice again; `actions` are up to three of ntfy's own `view`, `http` and `copy`. |
| `POST /admin/ntfy/retract` `{"id","topic"?}` | Takes one in `log` back. `topic` says which, where one ID went to two topics. `{ok: true}`. |

`400` says what about the notice or the changes cannot be sent, `404` is one that is not in the list any more, `409` that
ntfy is off, not set up or did not take it, with ntfy's reason, or that another ntfy server took the notice, and
`429` too many in a minute.

### Preview pictures

The pictures people's own panels share of the streams they watch. `GET /admin/stills` is
`{stills, blocked}`: each still `{handle, title, version, at, byUserId, byUsername, byDisplayName}`,
its picture at `GET /stills?handle=&v=<version>`, and each person blocked from sharing them
`{userId, username, displayName, blockedAt}`. Here `at` and `blockedAt` are text, such as
`2026-12-01T19:30:00Z`. `DELETE /admin/stills?handle=` removes one, `POST /admin/stills/block
{"userId"}` stops somebody sharing them and `DELETE /admin/stills/block?userId=` lets them again, all
`{ok: true}`. `404` when there is no such picture or person, `500` when the list could not be read or
saved.

### Sounds

`GET /admin/sounds` is `{on, readable, bot, totals, sounds, blocked}`.

- `bot` is `{ok, line?}`: whether the plugin's Mumble user can play, and a sentence that says so.
  `POST /admin/sounds/check` looks now and answers the same.
- `totals` is `{sounds, bytes, people}`.
- `sounds` are `{id, name, emoji, ownerId, owner, ms, bytes, level, at, ok}`; `ok` is `false` for one
  whose sound is missing.
- `blocked` are `{userId, username, name, by, at}`, with `by` a name.
- `POST /admin/sounds/remove?id=` removes anybody's sound: `{ok: true}`. `GET /admin/sounds/audio?id=`
  is any sound, as `GET /sounds/audio`, header included.
- `POST /admin/sounds/block` `{"username", "blocked"}` turns the soundboard off for somebody, or on
  again: `{ok, userId}`. `404 no_such_user`, `409 full` at 50 people.
- `POST /admin/sounds/restart` begins an empty board when the stored one cannot be read (`readable`
  is `false`), and is `409 readable` when it can.

### Connected accounts

Each of `GET /admin/twitch`, `GET /admin/steam` and `GET /admin/hytale` says how that service is set up
and who has connected it. None carries a secret, and none says what anybody is doing on Steam.

| | Twitch | Steam | Hytale |
| --- | --- | --- | --- |
| Set up | `enabled`, `embed`, `credentials`, `callbackUrl`, `callbackProblem`, `embedProblem` | `enabled`, `keySet`, `keyProblem`, `callbackUrl`, `realm`, `callbackProblem` | `enabled`, `credentials`, `callbackUrl`, `callbackProblem` |
| How it goes | `problem`, `lastTry`, `lastGood`, `hours` `{channels, seconds, halted, purging, quarantined}` | `problem`, `lastTry`, `lastGood`, `callsToday`, `asked`, `answered`, `quarantined` | `problem`, `quarantined` |
| `people` | `{userId, name, login, twitchName, since, live, allDay}` | `{userId, name, steamName, url, since, active, deleted}` | `{userId, name, hytaleName, since, active, deleted}` |
| `blocked` | `{userId, name, since}` | the same | the same |

A problem is `""` or a sentence to show, and `callbackUrl` is the address to register with the
service. `quarantined` says that a stored list could not be read and was set aside: deleting all of
that service's data clears it. The changes, for `twitch`, `steam` and `hytale` alike, are all
`{ok: true}`:

| Read | Does |
| --- | --- |
| `DELETE /admin/twitch?user=` | Disconnects somebody. With `&block=1`, stops them connecting again too. |
| `DELETE /admin/twitch?all=1` | Deletes everything kept of that service. |
| `POST /admin/twitch/block` `{"userId", "blocked"}` | Blocks somebody, which also disconnects them, or unblocks them. `{"all": true, "blocked": false}` unblocks everybody. `409` at 500 people. |
| `POST /admin/twitch/allday` `{"userId", "allDay"}` | Twitch only: says that a channel is on the air around the clock, or that it is not. `404` for somebody who has not connected, unless this takes off a mark kept from their last connection. |

## Levels

From 4.8.0, while an admin has turned on **Let people earn levels by chatting** (off until then),
people earn XP for their messages, and XP makes a level. The server decides everything: who earns,
how much, and each level. A client draws what it is given and works out no level itself.

**In the snapshot** (`fixtures/snapshot-levels.json`), while levels are on:

```jsonc
"levels": { "version": "7d85…" }   // when to read GET /levels again; absent while levels are off
```

`version` moves whenever the list in `GET /levels` does: somebody's first XP, somebody taken off
it, or a level changed. More XP inside the same level does not move it.

**`GET /levels`** (`fixtures/levels.json`) is everybody's level, for everybody with any XP whose
account is not deactivated:

```jsonc
{ "version": "7d85…", "people": { "<Mattermost user id>": 3 } }
```

A client shows "Lv N" beside the name of everybody listed, `Lv 0` included. While levels are on,
an account that is not a bot or a guest and is not listed is `Lv 0` too. A bot or a guest that is
not listed shows nothing.

**`GET /levels/person?id=`** (`fixtures/levels-person.json`) is one person's rank card:

```jsonc
{ "level": 3, "xp": 600, "levelXP": 125, "nextXP": 295, "rank": 1, "messages": 2 }
```

The bar on a card is `levelXP` of `nextXP`. Read it when a profile opens, not before.

**The Chat board** is in `GET /boards` while levels are on and anybody has XP
(`fixtures/boards-chat.json`): `chat`, the ten with the most XP, and `chatTotal`, how many have any.

```jsonc
"chat": [ { "rank": 1, "title": "Bob Turner", "xp": 600, "level": 3, "userId": "…", "username": "bob", "displayName": "Bob Turner" } ],
"chatTotal": 3
```

`title` is the name to show. `boards.version` moves when a place on it, a name or a level changes,
and not for XP alone, as it does not for a board's seconds.

**What earns.** A plain message somebody types in a channel, with a session, at most once a minute
(the admin's cooldown), with at least 3 letters or digits once links, mentions, emoji and formatting
are taken out, and not the same words as one of their last 10 that earned. Never a direct message, a
post from a bot, a webhook or a plugin, a guest's, an imported or shared channel's post, or a
message in a channel the admin listed. Group messages only while the admin allows them. More than 8
messages in 30 seconds in channels that earn stops somebody earning for 5 minutes. A message earns a
random whole number of XP between the admin's two settings (15 and 25 at first), times the rate.
Level `n` takes `5n² + 50n + 100` XP to leave, so level 1 is at 100 XP and level 10 at 4,675.
Deleting one of somebody's last 20 messages that earned, within 24 hours of posting it, takes its
XP back; any other message keeps its XP. A deactivated account is taken off `GET /levels`, the Chat
board and the ranks, and keeps its XP: once the account is active again, it is back with the level
it had within ten minutes.

**A level reached** is said by the plugin's bot as "<name> reached level N.": by default to that
person only, in the channel they wrote in, or, as the admin chooses, posted there or in a channel
the admin named, or not at all.

Each node writes what it counted at most every 30 seconds, and at once when a level changes; a
node reads what the others wrote every 30 seconds. So a level reached shows everywhere within
moments, and XP inside a level on another node may be up to a minute behind. On a server with more
than one node, an admin's Set, Reset and Reset everybody clear only XP already written, so XP
another node counted in the 30 seconds before can come back; each node keeps its own cooldown, and
the other nodes take a deactivated account off within ten minutes.

## Push notifications

An addition to revision 4, from 4.1.0: `push` in `GET /access`, the routes `/me/push`,
`/me/push/confirm` and `/me/push/test`, the plaintexts below, and `pushAlert` in a system admin's
`GET /me`. A client that does not read them loses nothing. A client offers push from plugin 4.1.0
(the `version` in `GET /access`) and only while `push.state` is `on`.

When Mattermost decides to push to somebody (its own rules: notification preferences, status,
muting, its push contents setting), the server sends an end-to-end encrypted Web Push (RFC 8030;
RFC 8291 `aes128gcm`, one record of record size 4096, padded to a multiple of 1024 bytes of
plaintext; VAPID, RFC 8292) to the UnifiedPush address each of that person's sessions registered.
Each push is at most 4096 bytes, sent with `TTL: 86400` and `Urgency: high` whatever its type. A
`message` or `clear` push goes only when Mattermost decides to push, so only while its own push
notifications are switched on (`hello`, `test` and `ended` do not wait for them); pushes other
plugins make (Calls) are not sent. While an admin has push switched off, nothing at all is sent,
not even what was waiting to go.

`push` in `GET /access` is `{state, key?, reason?}` (`fixtures/access-push-on.json`, and
`access.json` for off): `state` is `on` or `off`; `key`, while `on`, is the server's VAPID public
key (the uncompressed P-256 point, base64url without padding, 87 characters), which a client gives
its distributor as `vapid` and the server as `key`; `reason`, while `off`, is a sentence to show
("Push notifications are switched off on this server.", "Push notifications are not ready on this
server yet. Try again in a moment." while the server's push key is not loaded, or why Mattermost
pushes to nobody, naming the System Console page). Reading it costs the server no store read.

A registration is the session's: the session that makes the request (another session of the same
person registers on its own; at most 8 a person, a ninth replacing the one least recently seen). It
lasts as long as the session, and goes when the session is over, or still cannot be read about a
minute after it first could not be, while other sessions can be (with one `ended` push first, to a
registration whose `hello` was confirmed), when the push server answers `404` or `410` (to a
`hello`, the registration waiting for it reads as `failing` instead), or when the client takes it
back. Mattermost answers a session that is no more and a store that fails alike, so while no
session can be read, none is taken as over, and nothing is sent to one that cannot be read. The
client need not do anything to keep it: the server's daily sweep writes a registration
again, once it is 30 days old, while its session stands. One the server has not written for 90 days
is gone (which takes the plugin being disabled for about two months), and `GET /me/push` then
answers `none`.

| Route | For | Notes |
| --- | --- | --- |
| `PUT /me/push` `{endpoint, p256dh, auth, key}` | anybody signed in; 6 in 10 minutes a person for a registration the server does not hold already | `endpoint` the UnifiedPush address (at most 1000 bytes; `https`, or `http` only to a push server the admin listed; no user name, no fragment); `p256dh` the client's P-256 public key and `auth` its 16-byte secret, both base64url without padding; `key` the `push.key` it registered with. The same four as the session's confirmed registration: `{"state":"confirmed",...}` and nothing sent. Anything else: `{"state":"pending",...}` (`fixtures/push-pending.json`), and a `hello` goes to the new address about 3 seconds later; a confirmed registration stays in use until the new one is confirmed. The same four as the pending registration made less than 10 seconds before: answered as it stands, with no new `hello`, and not counted against the 6. `400 bad_request` with a sentence that quotes nothing it was sent (an address at `localhost`, a name under `.localhost` or a refused address written out is refused unless the admin listed its push server; one on another port than 443 at the server's own public address or another in its network reads as `failing` after its `hello` instead); `400 push_key` when `key` is not the server's (`fixtures/refusal-push-key.json`): read `GET /access` and register with the current key; `503 unavailable` with `push.reason` while push is off (`fixtures/refusal-push-off.json`); `503 store` with `push.reason` while push is switched on but the server's push key is not ready yet. |
| `POST /me/push/confirm` `{nonce}` | anybody signed in | The `hello`'s `nonce`: the pending registration becomes the session's. `{"state":"confirmed",...}` (`fixtures/push-confirmed.json`). `409 conflict` for a nonce that is not the latest one, or older than 10 minutes (`fixtures/refusal-push-conflict.json`): a superseded hello, to be ignored. `503` while off. |
| `GET /me/push` | anybody signed in | How the session's registration stands (`fixtures/push-state-*.json`), below. Works while off. |
| `DELETE /me/push` | anybody signed in, never metered | Takes the session's registration (and one waiting) away: `{"state":"none"}`. What was waiting to go to it is not sent any more; a push already on its way still arrives. Works while off, and is not refused by the app check (see "The app check"). |
| `POST /me/push/test` | anybody signed in, 3 a minute | Sends a `test` push to the session's confirmed registration: `202` (`fixtures/push-test.json`). `409 conflict` with none; `503` while off. |
| `GET /admin/push` | a system admin, whatever the lock | The System Console's card (`fixtures/admin-push.json`): `{on, ready, mattermost, mattermostProblem?, people, devices, hosts: [{host, devices, working, waiting, failing, failingSince?, refused}], full?, problem?, dropped?}`. Never anything by person. |

Every one of these routes answers `503` with the code `store` when the server could not read or
write its push records, and so do `PUT`, the confirm and the test while push is switched on but the
server's push key is not ready yet, and every one the app check guards when, under `require`, it
could not read its app check records: nothing was changed, and asking again later can work, so a
client keeps what it still has to send (the `PUT`, the confirm). `503 unavailable` from them means
only that push is off on this server.

The answers of the `/me/push` routes are `{state, host?, status?, kind?, since?}`: `host` the push
server's host (with its port when it is not the scheme's own); `since` when the state began (Unix
ms). `state` is:

- `none`: no registration for this session (register: `PUT`);
- `pending`: registered, the `hello` not yet confirmed (no `hello` within 45 seconds: ask
  `GET /me/push` again; `PUT` again, a few times at most, only while it still says `pending`); a
  `hello` is tried twice, 2 seconds apart, even while its push server is paused for other pushes, so
  one that cannot be delivered reads as `refused` or `failing` (`404` and `410` as `failing`, `kind`
  `answer`) within about 30 seconds of the `PUT`, unless the server is already sending as many pushes
  as its limits allow; a `hello` the push server answers `507` (ntfy's answer while the phone's ntfy
  has not connected yet) keeps it `pending`, and is tried again after 2, 5, 10 and 20 seconds and
  then once a minute while the pending registration lives (10 minutes from the `PUT`) and is the
  latest; one answered `507` and then another answer to try later reads as `failing`;
- `confirmed`: pushes go to it;
- `refused`: the push server answered `status` (`401` or `403`); the server tries it with one
  message at most once an hour, and one that goes through makes it `confirmed` again, as registering
  again does; for ntfy, often a server that does not allow anonymous publishing to `up*` topics;
- `failing`: sends kept failing (ten in a row, or an hour of nothing else with at least three
  failures) and it is sent one message at most every ten minutes, and nothing else; one that goes
  through makes it `confirmed` again, as registering again does; `kind` says how: `unreachable` (no answer), `address` (this
  server's address rules refuse the push address: one whose host is written as an internet address
  the rules refuse, or one the rules no longer allow, such as a host since taken off the list; a
  name that leads only to addresses the rules refuse reads as `unreachable`), `certificate` (its
  certificate did not verify) or `answer` (it answered, but not with a yes);
- `refresh`: the registration was made with a key the server no longer has: register afresh with
  the distributor with `push.key`, then `PUT`.

A `refused` or `failing` registration waiting for its `hello` reads as that, about the new address.
While a registration waits for its `hello`, its key is the one that decides `refresh`: the `PUT`
after a key change, with the new key, answers `pending`. While the server has no key loaded (it
says `off` in `GET /access`), `GET /me/push` answers from what it holds, never `refresh`.

**The plaintexts.** JSON, every field always there (`fixtures/push-payload-*.json`). `v` is 1: a
client drops a push with another `v`, one that does not decrypt or parse, and one whose `user` is not
the account it signed in as. `at` is the server's clock (Unix ms) when Mattermost decided to push,
or when the server made the hello, test or ended push.

- `message`: `{v, type, user, post, channel, root, team, sender, sender_name, channel_name,
  channel_type, text, crt, id_loaded, from_webhook, at}`: what Mattermost put in its own push for
  the server's push contents setting, and nothing it left out. `text` is cut to fit on a character
  boundary, ending "…". `crt` is whether the reader has collapsed threads. With `id_loaded`, only
  `post`, `channel`, `root`, `team` and Mattermost's generic `text` are there and `sender` is
  empty: the client fetches the post itself. Mattermost's sub type and icon override are left out.
- `clear`: `{v, type, user, channel, root, crt, at}`: the reader has read that channel (`root`
  empty) or that thread elsewhere.
- `hello`: `{v, type, user, nonce, at}`: answer with `POST /me/push/confirm`.
- `test`: `{v, type, user, at}`: the answer to `POST /me/push/test`.
- `ended`: `{v, type, user, at}`: the server found the session over, or could still not read it
  about a minute after it first could not, while it could read others, and dropped the
  registration; it sends nothing more there. A session that could not be read may still stand,
  so the client asks Mattermost (`GET /api/v4/users/me`) and signs out only on Mattermost's own
  `401` (its error, with an `id`), asked twice a second apart; when the session answers, it
  registers again (`GET /me/push` says `none`).

A push is not stored by the server and not sent again: what was waiting to go when the plugin
stops or restarts is lost.

## Voice

The snapshot's `voice` object is who is on the voice server (Mumble) the plugin connects to, as
read by the plugin's own connection there. From 4.3.0, an addition to revision 4, it also carries
the voice server's channels, and for each person their session, their channel, whether they are
deafened and whether they are there through Matty; and `GET /access` carries `voice`. A client
that does not read them loses nothing.

**In the snapshot** (`fixtures/snapshot.json`), only while an admin has voice switched on; absent
otherwise (`fixtures/snapshot-quiet.json`):

```jsonc
"voice": {
  "connected": true,                  // the plugin is connected to the voice server now
  "channels": [                       // from 4.3.0: the channel tree, in the order to draw it
    { "id": 0, "name": "Test", "depth": 0 },
    { "id": 2, "name": "Gaming", "parent": 0, "depth": 1 },
    { "id": 4, "name": "Duo", "parent": 2, "depth": 2, "max": 2 },
    { "id": 1, "name": "Lobby", "parent": 0, "depth": 1 }
  ],
  "people": [                         // everybody connected to the voice server
    { "session": 5, "name": "Bob", "userId": "u-bob", "channel": 2, "muted": true, "deaf": true },
    { "session": 12, "name": "dave (Matty)", "userId": "u-dave", "channel": 1, "phone": true },
    { "session": 7, "name": "Guest" }
  ]
}
```

- **`connected`** false: the plugin is not connected to the voice server just now (it is down, it
  refused the plugin, or the plugin is still connecting), and `channels` and `people` are absent.
  That is not "nobody is in voice": a client shows nothing and claims nothing. Connected with
  nobody there, `people` is absent.
- **`channels`**, from 4.3.0: every channel of the voice server, in tree order: a channel before
  the channels under it, and channels under the same one by their position on the voice server and
  then by name. `id` is always there, `0` included: `0` is the root. `parent` is the id of the
  channel it is under, `0` included, on every channel but the root, which has none. `depth` is `0`
  for the root, `1` under it, and so on. `max` is how many people the channel takes, only when it
  has a limit of its own (a channel without one takes as many as the voice server's own setting
  allows, which the plugin is not told). A channel whose parent the plugin was not told of is left
  out, with the channels under it. Absent from servers before 4.3.0: a client then draws the people
  as one list.
- From 4.4.0, while an admin has set **Channels to show**, `channels` holds only the channels listed
  there and the channels under them, in the same order (`fixtures/voice-shown.json`). A shown
  channel whose parent is not shown has no `parent` and `depth` `0`, and the channels under it count
  their `depth` from there, so more than one channel may have no `parent`. The shapes are the same.
- **`people`**: one for each connection to the voice server, sorted by name (in any case, then
  exactly), the plugin's own connection and the names an admin hides left out, and from 4.4.0
  everybody in a channel that **Channels to show** leaves out: they are not in voice as far as a
  client is told. The same person may be there more than once (a desktop and a phone), each with
  their own entry.
  - `session`, from 4.3.0: the voice server's number for the connection, which tells two entries
    apart while both are connected. Somebody who connects again has another.
  - `name`: as the voice server knows them.
  - `userId`: the Mattermost account they are, when the server could tell: for somebody there
    through Matty, the account that joined, whatever the name; for anybody else, by the server's
    name rules (the admin's list of names that differ, and, when an admin allows it, a name that is
    a username). Absent: nobody the server knows.
  - `channel`, from 4.3.0: the id of the channel they are in. Absent is `0`, the root.
  - `muted`: silent, for whatever reason: muted or deafened, by themselves or by an admin, or not
    allowed to speak in the channel they are in.
  - `deaf`, from 4.3.0: deafened, by themselves or by an admin. Somebody deafened is `muted` too.
  - `phone`, from 4.3.0: there through Matty, on a connection the plugin holds for them.
- `people[id].voice` in the people index is the same people by account, `muted` only when every
  entry of theirs is (see "The people index").
- Who is speaking is not in the snapshot.
- A change to the channels or to anybody's entry is sent as a new snapshot (the `streams` event),
  at most once every two seconds, a run of changes as one; a change nobody draws (a channel's
  description, somebody's comment) sends nothing.

**In `GET /access`**, from 4.3.0, only while voice is on (`fixtures/access-voice.json`): `voice` is
`{talk, reason?}`. `talk` is `on` while a Matty may join a voice channel and talk from it, and
`off` otherwise; `reason`, with `off`, is a sentence to show ("Talking from Matty is switched off
on this server."). A client shows the channels and the people from the snapshot whatever `talk`
says, and offers joining only while it is `on`.

### Talking from Matty

From 4.3.0, a Matty may join the voice server's channels and talk there, through the plugin: the
phone opens one WebRTC connection, audio only, to the Mattermost server, and the plugin holds a
Mumble connection for the reader and passes the voice between them without decoding it. Every route
here needs `X-Requested-With: XMLHttpRequest` (else `403 forbidden`), takes and answers JSON of at
most 64 KiB (else `413 too_large`), and is never cached.

**`GET /access`'s `voice`** (`fixtures/access-voice.json`, `fixtures/access-voice-on.json`):
`talk` is `on` while all of these hold: an admin has switched it on with a voice server set, the
server's voice port is open with addresses to give phones, the plugin's own connection to the voice
server is connected, and Mattermost is not a cluster. Otherwise `off`, with `reason`, one of:

- "Talking from Matty is switched off on this server."
- "Talking from Matty works on a single Mattermost server only."
- "The voice server is not connected."
- "The voice port must be between 1024 and 65535."
- "Talking from Matty is not working on this server just now." (the port or the addresses; the
  admins are told why)
- "Talking from Matty is starting on this server. Try again in a moment."

A client offers joining only while it is `on`, and asks again after a `503 unavailable` from a
voice route.

From 4.8.0, `voice` also carries `tcp: true` while the server takes voice over TCP as well
(**Also take voice over TCP** on, its TCP port open and taking connections, and `talk` `on`;
`fixtures/access-voice-tcp.json`); absent otherwise. A client offers TCP candidates (active, RFC
6544) only while it is `true`: the server counts them against the offer's limit (below), and before
4.8.0, or with it absent, takes none of them.

| Route | For | Notes |
| --- | --- | --- |
| `POST /voice/join` `{channel, muted, deafened, sdp}` | linked or let in, 6 a minute | `200 {sdp, session, channel, name}` (`fixtures/voice-join.json`): the answer to the offer, with every candidate (no trickle); the reader's session number on the voice server; the channel they are in; and the name they have there, `"<username> (Matty)"` or, on a voice server that does not take it, `"<username>.matty"`. `channel` is required, `0` (the root) included; `muted` and `deafened` say how to join, deafened being muted too. A join by somebody who has a voice session takes it over, on the voice server's connection the session has, and the old phone is told `replaced`. From 4.4.0 the mute and deafen are answered at once, as asked, and a join that changes the channel can take up to a second longer than the voice server's answer: the move waits for its turn among the session's own messages. A join to the channel the reader's session already sits in is not refused, even one that **Channels to show** leaves out. |
| `POST /voice/move` `{channel}` | linked or let in, 60 a minute with `/voice/state` | `200 {channel}` (`fixtures/voice-move.json`). From 4.4.0 a move can take up to a second longer than the voice server's answer, waiting for its turn as a join's move does, and a move to the channel the session is in answers at once, even one that **Channels to show** leaves out. |
| `POST /voice/state` `{muted, deafened}` | the same | `200 {muted, deafened}` as asked (`fixtures/voice-state.json`), at once, without waiting for the voice server to take them: `self` says when it has. Deafened is muted too. From 4.4.0, asking again for what was asked while `self` still says otherwise sends it to the voice server again in the session's next turn. |
| `POST /voice/leave` | anybody signed in, never metered | `200 {left}` (`fixtures/voice-leave.json`): whether there was a session to end. Answered whatever `talk` says, whatever the reader's access and whatever the app check found: leaving is never refused. |
| `GET /admin/voice` | system admins | The System Console's card (`fixtures/admin-voice.json`); from 4.10.0, `certificate` is what the last connection to the voice server found of its certificate, `{name, passed, problem?, refuse, until?}`: the name it was checked for, whether it passed, the sentence for why not (from 4.11.1 with what to do about it, as sentences after it, where the server knows), whether one that fails is refused, and when it ends (ms), absent until the voice server has been reached under the settings as they are; from 4.8.0, while talk is on, `tcp` is whether **Also take voice over TCP** is on, `tcpOpen` whether phones are given its TCP port and it takes connections, and `tcpProblem` the sentence for why not, each absent while false or empty; from 4.4.0, while the voice server is connected, `unmatched` is the lines of **Channels to show** that name no channel, and `several` the ones that name more than one: `[{line, paths, more?}]`, `paths` being the first five channels the line names, each as a line would name that channel alone (`/Lobby` right under the root, `Gaming/Duo` deeper, the root as `Lobby (the root)`), and `more` how many more it names. Whether the voice server is connected or not, `tooLong` is the lines of the setting longer than 256 characters, which are not used, each as its first 40 characters and `…`, and `dropped` how many lines come after the first 200, which are not used either. |

**The offer** has exactly one audio section with `a=sendonly` offering Opus (the microphone, with
the `urn:ietf:params:rtp-hdrext:ssrc-audio-level` header extension: without it the reader is never
heard), one to eight audio sections with `a=recvonly`, one data channel section, and at most 16
candidates in any one section (from 4.8.0, 16 TCP candidates and 16 others, counted apart);
anything else, or a section with port 0, is `400 bad_request`. The server sends
nothing to a candidate whose address is unspecified, multicast or broadcast. For one connection it
takes at most 512 of the phone's addresses, the offer's candidates (each repeat counted) and any that
a connection check comes from later; it answers no check from one more, and the connection goes on over
those it took. It never opens a TCP
connection: the offer's passive TCP candidates are left out line by line, and an offer still
holding one after that is `400 bad_request`. The phone opens the
data channel `voice` itself, and no other: a second data channel, or one by another name, ends the
connection at once. A connection has at most 32 streams of RTP and RTCP, and one more ends it too: a
stream number (SSRC) counts once for the RTP sent under it and once for the RTCP that names it, and a
phone with four `recvonly` sections needs about six. The
server answers the first `min(4, recvonly sections)` with a track each, Opus at payload type 111,
and the rest inactive. The server's candidates are host candidates on one UDP port, IPv4 only.
From 4.8.0, while `voice.tcp`, also passive TCP host candidates on the same port number.

**The tracks.** Each person the phone hears takes one track for as long as they talk: a spell of
talking starts with the RTP marker set, timestamps follow the voice server's own sequence (960 a
20 ms packet), and a track is free again 300 ms after its speaker's last packet. More than four
people talking at once: the fifth is not sent until a track is free. The microphone's voice goes to
the voice server only while the reader is talking by its audio level: from a packet at level 40 or
louder (a smaller number is louder, as RFC 6464 has it), until 400 ms after the last at 50 or
louder; and never while muted, deafened, muted by the voice server or not allowed to speak there.
From 4.4.0 it also waits for the voice server's word: nothing goes up, and the reader's own session
is not in `talking`, while the voice server holds the reader self muted or self deafened, whatever
was asked. A mute stops the voice at once; after an unmute it goes up once the voice server has
taken it.

**The data channel `voice`**: the server speaks, JSON text, one message each; the phone closes it
only by closing the connection. From 4.8.0 the phone may send one message, `{"type": "bye"}`
(`fixtures/voice-phone-bye.json`), as text, right before it closes the connection on leaving: the
session ends at once, as `POST /voice/leave` ends it, and the phone is told nothing. A bye from a
phone whose session another join has taken over ends nothing. Anything else the phone sends is
ignored. A client sends it only to a plugin of 4.8.0 or later.

```jsonc
{"talking": [12, 15]}        // the sessions heard on this phone now, and its own while its voice goes up;
                             // when it changes, at most ten times a second: changes closer together
                             // come as one, and the last message is always the set as it is
{"self": {"channel": 2, "muted": false, "suppressed": false, "selfMuted": true, "selfDeafened": false}}
                             // the reader's channel, muted by the voice server, not allowed to speak there,
                             // and the reader's own mute and deafen as the voice server holds them;
                             // when the channel opens and whenever the voice server's word on the
                             // session changes (it may repeat)
{"end": "kicked", "reason": "You were removed from the voice server: Spamming."}
                             // the session is over; the server closes the connection after it
```

(`fixtures/voice-signal-talking.json`, `-self.json`, `-end.json`.) `selfMuted` and `selfDeafened`,
from 4.4.0, are what the voice server holds, which may lag what the reader asked for, and differ
from it while the voice server has not taken it (it takes a user's own state messages only so fast,
and the plugin sends them again until it does); a reader that finds them missing takes them as
`false`. `channel` may name a channel that `channels` does not hold: one that **Channels to show**
leaves out, where a Mumble admin moved the reader, who stays connected. `end` is one of `kicked`,
`banned`, `mumble` (the voice server's connection was lost, or its settings changed, or the plugin
is stopping, restarting or being upgraded, "Voice is restarting on this server.": joining again
can work), `replaced` (another join took the session over), `off` (talk was switched off, the
reader may no longer watch, or, from 4.4.0, the join came from a Matty below a minimum that has come
into force, with the refusal's sentence; see "A minimum Matty") and `session` (the Mattermost
session that joined has ended). `reason` is a sentence to show. A leave, or a phone that never came
back, gets no `end`.

**A phone that loses its connection** (closed, failed, or disconnected for 5 seconds, or with more
than 64 KiB of the data channel's messages not taken) leaves its session in place for 45 seconds,
deafened on the voice server; a join in that time takes it over without a new connection to the voice
server. After that the session ends. From 4.8.0 a phone whose
connection has not come up 10 seconds after its join was answered has lost it too; and the 45
seconds run on through joins that take the session over until one of their phones connects, so
each session of a phone that cannot reach the voice port ends 45 seconds after its first connection
went, however often it joins again in that time; a join after that makes a new one. A join that
takes over a session whose phone has not connected leaves the voice server's mute and deafen as they
were (deafened, for a session whose phone went) until that join's phone connects; then the voice
server is asked for the mute and deafen the join asked for. So the first `self` on that phone's data
channel may still say deafened, and a later one follows once the voice server takes the ask.

**Refusals** (with the usual body):

| Status and code | When |
| --- | --- |
| `503 unavailable` | `talk` is off (the sentence is `voice.reason`, `fixtures/refusal-voice-off.json`); the voice server could not be reached or did not answer (from 4.8.0 also when it does not let a join in within 15 seconds, the other name included, or does not answer a join's move: "The voice server did not answer.", the latter with `retryAfterMs` 2000, and the session that join made then waits, deafened, as for a phone that lost its connection, for the next join to take it over); the connection to it was lost; 50 people already talk from Matty on this server; or the plugin's own limit of connections to the voice server is used up for now, with `retryAfterMs` (`fixtures/refusal-voice-budget.json`). Worth trying again, after `retryAfterMs` when there is one. |
| `404 not_found` | No such channel on the voice server, or, from 4.4.0, one that **Channels to show** leaves out and the reader's session is not in (`fixtures/refusal-voice-not-found.json`). |
| `403 voice_denied` | The voice server did not let the reader into that channel: "The voice server did not let you into that channel." (with its reason after a colon when it gave one, up to 200 characters of it and then `…`), or "That channel is full." (`fixtures/refusal-voice-denied.json`); or a Mumble admin kicked or banned the reader while the join was under way, with the sentence the `end` of a kick or a ban has. A move (`POST /voice/move`) the voice server does not answer is answered with the first sentence too; from 4.8.0 a join's is a `503` (above). |
| `409 voice_refused` | The voice server refused the reader's connection: the server password, the server full, its Mumble version, a certificate needed, or the name (one it does not take, one in use, or one registered to somebody else) (`fixtures/refusal-voice-refused.json`). Asking again does not help until an admin changes something. |
| `409 conflict` | A move or a change with no voice session. |
| `400 bad_request` | No `channel`, an offer of another shape, a body that is not JSON, or an account with no username. |
| `429 rate_limited` | More than 6 joins a minute, or 60 moves and changes; or a third join in two minutes that needs a new connection to the voice server ("You have joined voice too often just now. Try again in a moment."), with `retryAfterMs`. A join that takes over the reader's session needs none. From 4.8.0 a server whose admin marked the voice server's autoban as off never refuses a join for that. |
| `403 locked`, `watch_only`, `app_outdated`, `app_unverified`, `503 store` | As everywhere. |

## What a client must do

1. **Never dress a loaded address as its own request.** `X-Requested-With: XMLHttpRequest` says
   "this client decided to make this request". Some reads here are answered only with it (the
   soundboard's audio, the caller's stream profile, the reads
   [for system admins](#for-system-admins)), because in a browser a picture in a post
   cannot carry it. A native client chooses its own headers, so it keeps the rule itself: nothing
   it loads as a picture, as video or as a download sends that header. Such loads send the session
   token only, and only to the signed-in server's exact origin. (The title search, which asks a
   provider outside, is a `POST` and does not rest on this. The GIF picker's searches ask one too and
   are `GET`s, as GIPHY's own library makes them: [the GIF picker](#the-gif-picker) says what they answer.)
2. **Ask while playing.** Nothing can end a playing stream from outside: the relay only carries
   its start. While a stream plays, on screen or not, the player asks `GET /access` at least once a
   minute and stops when the answer is `locked` or `configured` is false. `unknown` takes nothing
   away.
3. **Ask after a refusal.** An answer coded `locked` or `watch_only` from any route means what the
   client holds about the reader is behind: ask `GET /access` (not more than once in two seconds).
   And show the refusal's own sentence: see "A refusal".
4. **Show a locked reader nothing about anybody's Steam or Hytale, or which Twitch channel they
   connected**, whatever was fetched before the lock: drop it when access goes. Who is live on Twitch
   is in the snapshot, which everybody gets.
5. **Never put a token in a query string.**
6. **Read conditionally.** Send the tag of the copy in hand with every re-read of `/streams`,
   `/accounts`, `/boards` and `/banners`. After the client's own write, the change arrives as a push or an
   event; there is no need to read everything again.
7. **Decide nothing about awards.** Draw `people[id].awards` beside a name, `streams[].awards` on a
   card and `people[id].rows` on a profile, as given. A client that ranks a board itself, or applies
   somebody's choice, will sooner or later disagree with the other one.

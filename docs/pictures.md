[The Matty Plugin manual](README.md)

# Pictures from other sites

## What it is

People post GIFs and pictures that are on other sites, and links whose preview has a picture. Without
this, every person's app fetches each of them from its site again and again: the site sees everybody's
address, a slow site is slow for everybody, and a picture is gone the day its site is.

With **Keep copies of pictures from other sites** on, this server fetches a picture the first time
somebody looks at it and keeps the copy. Everybody after that gets the copy. The site is asked once
and sees this server.

Where there is no copy, because the site is left alone, refuses or has no https, or the picture is too
large or of another kind, it loads as it did before: through Mattermost's own image proxy when that is on, and
otherwise from the site itself, which then sees the address of whoever looks. If hiding people's
addresses matters to you, switch Mattermost's image proxy on as well, as in step 3 below, also when
everybody uses the apps.

It is off by default. It is not Mattermost's own image proxy, which hides people's addresses but keeps
nothing and asks the site every time; the two work together, as below.

## Switching it on

1. **System Console > Plugins > Matty > Pictures from other sites**, switch on **Keep copies of
   pictures from other sites**, and save. Mattermost's **File Storage System** has to be **Local file
   system**; on any other nothing is kept, and the server log says so.
2. **Matty for Android and Matty Plasma** use the copies from then on. There is nothing to set.
3. **Browsers, and Mattermost's own apps**, load pictures the way Mattermost tells them to, so they need
   two things more:
   - **System Console > Environment > Image Proxy**: **Enable Image Proxy** on, and **Image Proxy Type**
     `local`. Mattermost then sends every picture from another site through its own server.
   - The lines of [`examples/npm-picture-copies.conf`](../examples/npm-picture-copies.conf) in the
     reverse proxy in front of Mattermost. In Nginx Proxy Manager, that is the **Advanced** tab of
     Mattermost's proxy host. They ask Matty Plugin for its copy first, and Mattermost for whatever
     there is no copy of.

   Mattermost's image proxy asks sites under its own rules, which are looser than the plugin's:
   any port, an address given as a number, no limits, no list of sites to leave alone. **It also hands
   any member whatever your public address shows to a request from the inside**, if that is labelled as a
   picture. If your reverse proxy lets the Mattermost server, or the network it is on, see something
   that others can't, change that first, or have `@mattermost_image` in the lines above answer
   `return 404;`. More is in [Security posture](security.md#pictures-from-other-sites).

   Without the second, browsers still see every picture, through Mattermost, and nothing is kept for
   them.

**To see that it works**, open a message with a GIF from another site in a browser, look at the GIF's
request in the browser's developer tools, and find `X-Matty-Picture: copy` in the answer. It is
missing when the picture came from Mattermost's proxy.

## GIPHY

GIPHY's GIFs are kept like any other. Know what you do there: GIPHY's rules for apps that use its API
([Prohibited Integration Practices](https://developers.giphy.com/docs/)) say not to store its GIFs, not
to pass requests for them through a server, and to load them from the app itself. Matty's GIF search
uses that API with your key, and GIPHY can switch a key off. **To keep to those rules, put `giphy.com`
in Sites to leave alone**: its GIFs then load as they did before.

Copies save GIPHY's servers the loading, not searches: those still go to its API and count towards your
key's limit. GIPHY's documentation does not say that loading a GIF counts. Only GIFs in messages are
copied, never the ones shown while somebody searches.

Mattermost's own image proxy, while it is on, passes GIPHY's GIFs through your server whatever the list
says: it has none of its own.

## What is kept, and for how long

- **GIF, PNG, JPEG and WebP**, up to 20 MB each, exactly as the site sent them, unless you have
  [large GIFs made smaller](#making-large-gifs-smaller-a-test). Not SVG, which can hold a script, and
  nothing else. A site that marks its pictures as private or not to be stored is
  taken at its word.
- **In** `<FileSettings.Directory>/ceo.villa.matty/kept-pictures/`, up to **Space for copies (GB)** (2)
  and 20,000 pictures. When either is full, the copies nobody has looked at for longest make room; one
  that only one person ever looked at counts as a week older than it is. New
  ones stop while the disk has less than 2 GiB free, or 5% of it if that is more. The files are named
  by a hash, and say the site's name and IP address but not the picture's address.
- **As long as the site says** in `Cache-Control`, but at least an hour and at most 30 days; seven days
  if it says nothing there. After that the copy is still shown while the site is asked, in the
  background, whether it is the same. If the site has no such picture any more, or refuses it, the copy
  goes. If it doesn't answer, the copy stays for 30 days more.
- **A copy nobody looks at** is not asked about again, and so goes 30 days after it was last to be
  checked: after about five weeks when the site says nothing, and 60 days at most.
- **The copies from a site you add to the list go**, also those that a link on another site led to, and
  for an IP address those that came from there, whatever its name was.
- **Deleting a message leaves the copy** of a picture it linked to, whether somebody deletes it or
  [History cleanup](history.md) does: the same picture can be in other messages. Nobody finds it
  without its address, and it goes like any that nobody looks at.
- **Switching it off deletes every copy.** So does nothing else: if you go back to a version of the
  plugin older than 4.12.0, or have Mattermost keep its files somewhere else, switch this off first, or
  delete the folder yourself.

A picture deleted at its site can therefore still be seen here until the copy is checked again. To be
rid of the server's copy at once, add its site to the list and save. Whoever has seen the picture may
go on seeing it from their own device: a browser for up to an hour, an app for as long as it keeps
pictures.

## Making large GIFs smaller (a test)

GIF is an old format, and a short scene from a film takes several megabytes in it. With **Make large
GIFs smaller** on, the copies of moving GIFs of 512 KB and more are made into an animated WebP, which
every browser and app that shows Mattermost has shown for years. It plays as long and as often, and looks
nearly the same.

It is off by default, and a test: whether it is worth it depends on what people post on your server. Once
an hour the server log says how many GIFs were made smaller, from how much to how much, how many were left as
they were, and what processor time all of them took (`Kept GIFs were made smaller`).

- **What it saves.** Of 42 GIFs from the documentation of published programs, 300 KB to 10 MB, 41
  became smaller, most to between a fifth and three fifths. Sixteen from GIPHY, in the size that is posted
  from Mattermost's and Matty's GIF search, came to a quarter of their size together. A GIF whose WebP would save less than a quarter stays as it is.
- **What it costs in time.** One GIF at a time, on one processor: a second or a few for most, half a
  minute for the largest, and never more than a minute. In an hour about 15 minutes at most in all, five
  of them for the GIFs that one person was the first to look at, and five for what was left over, which has
  its turn in a later hour. It has the lowest priority, but that counts only against what runs in the same container as
  Mattermost, and the time comes off that container's processor limit if it has one. On a busy server one
  GIF can take up to ten minutes by the clock.
- **What it costs in memory.** 40 to 150 MB while it works on an ordinary GIF, some 400 MB for one as large
  as a full HD screen, 550 MB for the largest, and never more than 768 MB. A GIF is begun only when that
  and some more is free, on the server and within the limits of Mattermost's container or service, and
  should memory run out all the same, this is what the kernel ends first.
- **Nobody waits for it.** Whoever looks at a new GIF is given it as it is. A few seconds later there is a
  WebP in its place, at the same address, and everybody after that is given that. Whoever has the GIF
  already goes on using it. The copies that were there before you switched it on have their turn within
  the next hours or days.
- **What is different.** A GIF somebody saves from a message is a `.webp`. A colour that was made of
  dots of others comes out a little smoother, and in a slow fade the picture changes in small steps. The site's own GIF is not kept beside it.
- **Only on Linux**, on an ordinary 64-bit processor (amd64 or arm64), and only where the kernel lets a
  program lock itself up, as it does under Docker's own rules. Anywhere else GIFs stay as they are, and
  the server log says so once.
- **Switching it off** deletes the copies that were made smaller. They are fetched again, as GIFs, when
  somebody looks at them. Do that too before you go back to a version of the plugin without the setting.

This is the one thing that makes the server read what is inside a picture that a stranger made. How
that is kept from being worth anything to them is in
[Security posture](security.md#reading-large-gifs).

## What is sent where

The server asks whatever public web site a posted picture is on, always over https. So anybody who can
post, or is signed in, decides which sites it asks. The request carries `MattyPlugin (pictures; …)` and
the address of this project as its `User-Agent`, and nothing about who is looking, which server it is, or
which message the picture is in; about a copy that is past its time, it also has the `ETag` and the date the site
gave with the picture. The site sees this server's public address, and when the picture was first
looked at.

Matty and Mattermost ask your server for a picture with its address in the query
(`…/picture?url=…`), so your reverse proxy's access log has the addresses of the pictures people look
at, as it has with Mattermost's own image proxy.

What keeps this from being used against you is in
[Security posture](security.md#pictures-from-other-sites).

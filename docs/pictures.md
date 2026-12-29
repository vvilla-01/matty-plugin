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
2. **Matty for Android** newer than 0.1.43 and **Matty Plasma** newer than 0.41.0 use the copies from
   then on. There is nothing to set. Older ones load the pictures from their sites as before.
3. **Browsers, and Mattermost's own apps**, load pictures the way Mattermost tells them to, so they need
   two things more. [Matty Plasma has to be newer than 0.41.0 first](#giphy).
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

GIPHY has its GIFs as animated WebP too, at the same address but for the ending. That is what this server
fetches, keeps and hands out for a GIF from GIPHY: the same clip in the same size, which plays about as
long and as often, in about a third of the bytes. Of 21 well-known ones 19 were an eighth to a bit over
half as large as the GIF, and two were larger. Where GIPHY has no WebP that moves, as for its "downsized"
GIFs, the GIF is kept. This server converts nothing for it: it copies what GIPHY has.

- **Update Matty Plasma before you put the lines of step 3 in place.** Up to 0.41.0 it takes nothing but a
  GIF for a GIF, and with those lines it shows a link in place of GIPHY's GIFs. Until everybody has a newer
  one, leave the lines out, or put `giphy.com` in Sites to leave alone.
- Whoever saves such a picture from a message in a browser saves a WebP. Attached to a message as a file, it
  stands still in Matty's apps, where a GIF plays.

Copies save GIPHY's servers the loading, not searches: those still go to its API and count towards your
key's limit. GIPHY's documentation does not say that loading a GIF counts. Only GIFs in messages are
copied, never the ones shown while somebody searches.

Mattermost's own image proxy, while it is on, passes GIPHY's GIFs through your server whatever the list
says: it has none of its own.

## What is kept, and for how long

- **GIF, PNG, JPEG and WebP**, up to 20 MB each, [without what is hidden in them](#hidden-data-and-names),
  and [GIPHY's GIFs](#giphy) as its own WebP. Not SVG, which can hold a script, and nothing else. A site
  that marks its pictures as private or not to be stored is taken at its word.
- **In** `<FileSettings.Directory>/ceo.villa.matty/kept-pictures/`, up to **Space for copies (GB)** (2)
  and 20,000 pictures. When either is full, the copies nobody has looked at for longest make room; one
  that only one person ever looked at counts as a week older than it is. New
  ones stop while the disk has less than 2 GiB free, or 5% of it if that is more. The files have
  [names that say nothing](#hidden-data-and-names).
- **As long as the site says** in `Cache-Control`, but at least an hour and at most 30 days; seven days
  if it says nothing there. After that the copy is still shown while the site is asked, in the
  background, whether it is the same. If the site has no such picture any more, or refuses it, the copy
  goes. If it doesn't answer, the copy stays for 30 days more.
- **A copy nobody looks at** is not asked about again, and so goes 30 days after it was last to be
  checked: after about five weeks when the site says nothing, and 60 days at most.
- **The copies from a site you add to the list go**, also those that a link on another site led to, and
  for an IP address those that came from there, whatever its name was.
- **As long as a message shows the picture.** Once a day the plugin looks which copies are still in use,
  and removes the others. It does so right after the night's [History cleanup](history.md) and
  [Database cleanup](database-cleanup.md), or by itself when that was 25 hours ago. It makes no
  difference whether a person deleted the message or a cleanup did.
  - **In use** is a picture that a message still shows: by its address, in an integration's card, in the
    preview of a link, or as the cover of a YouTube link. So is one in a channel's header, purpose,
    banner or bookmarks, in a draft or a scheduled message, in the announcement banner, in what people
    and bots say of themselves, and in an older version of an edited message, which its author can still
    look at. The note that a channel's header was changed is a message as well.
  - **A copy that is found nowhere** goes, unless it was fetched in the last six hours, or somebody other
    than the person it was fetched for looked at it in that time: the message may still be being written.
  - A link to a YouTube playlist keeps every copy of a YouTube cover, and an embedded Spotify player
    every copy of a Spotify cover: nothing says which one it shows.
  - A few pictures that are still shown are not recognised, such as one in the preview of a page with a
    very long address. The next look fetches those again.
  - This needs Mattermost on **PostgreSQL**. On any other database a copy goes by the other rules here.
    So it does while the messages cannot all be read: then no copy is removed, and the server log says
    why. A look that the server's end cut off is made up for a day later.
- **Switching it off deletes every copy.** A version of the plugin older than 4.12.0 leaves them lying: if
  you go back to one, or have Mattermost keep its files somewhere else, switch this off first, or delete the
  folder yourself.
- **Every copy also goes, and is fetched again when somebody looks**, when you go from 4.12.0 to a newer
  version, or back to 4.12.0, which keeps pictures with everything in their files. So it does when the files
  come to stand beside another database than the one they were made with: move or restore both together.

A picture deleted at its site can therefore still be seen here until the copy is checked again. To be
rid of the server's copy at once, add its site to the list and save. Whoever has seen the picture may
go on seeing it from their own device: a browser for up to an hour, an app for as long as it keeps
pictures.

## Hidden data and names

A picture file can hold more than the picture: where a photo was taken and when, the camera and its serial
number, the name of whoever made it, the programs it went through, a small older version of itself. And the
name it had at its site can say whose it is. **None of that is kept or handed out.**

- **What stays in a copy** is the picture as it was compressed, with what it takes to show it: its size and its
  dots to the inch, its colors, which way up it goes, and the timing of an animation. Nothing is compressed
  again, so it looks the same. Of a color profile the numbers stay, and its name, maker, date and texts go.
- **What goes** is everything else, whether it is known or not: Exif with the location, XMP, IPTC, comments,
  texts, thumbnails, content credentials, and whatever stands behind the picture's end. With them go the
  brighter version some phones add for HDR screens, so the picture shows as it does on an ordinary screen, and
  the short video in a "motion photo". A JPEG whose Exif asks for it to be shown smaller than it is shows at its
  full size.
- **A picture whose file is too broken to tell the picture from the rest** isn't kept. A JPEG, PNG or GIF that
  only lacks its end is, as far as it goes; a WebP that breaks off within the picture isn't.
- **Names.** Whoever saves such a picture in a browser gets a file with a name like
  `3f0c9a5be7d14c2a86b1f2e09d7c4a51.jpg`: 128 bits that nobody can guess, with nothing of the site, the
  address or the name it had there. It is the same for everybody who saves that picture here. The file on
  this server's disk has another such name. Both are worked out from the picture's address with a secret
  only this server has, so knowing the address doesn't give the name. Whoever is signed in here and asks for
  the picture gets the first one with it, and nobody gets the second.
- **What the server notes about a copy**, such as the name of the site it came from, is encrypted in the
  file. The picture itself is not.

**This covers the copies.** Where there is no copy, the picture comes as its site has it, hidden data and name
included: through Mattermost's own image proxy, which changes nothing in it, or from the site. To let browsers
have copies only, make `@mattermost_image` in the lines of step 3 answer `return 404;`. Pictures from sites
you leave alone, and those that can't be copied, are then missing there.

It finds what is beside the picture, not what somebody has worked into the picture itself: a face, a sign, a
watermark, or a text hidden on purpose among the packed data that draws it. Pictures people attach to a
message are not copies, and nothing here changes them.

Copies that 4.12.0 made still have all of it. The first start of a newer version removes them, and each is
fetched again, clean, when somebody next looks at it. One whose site no longer has it is gone.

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

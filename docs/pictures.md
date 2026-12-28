[The Matty Plugin manual](README.md)

# Pictures from other sites

## What it is

People post GIFs and pictures that are on other sites, and links whose preview has a picture. Without
this, every person's app fetches each of them from its site again and again: the site sees everybody's
address, a slow site is slow for everybody, and a picture is gone the day its site is.

With **Keep copies of pictures from other sites** on, this server fetches a picture the first time
somebody looks at it and keeps the copy. Everybody after that gets the copy. The site is asked once
and sees this server.

It is off by default. It is not Mattermost's own image proxy, which hides people's addresses but keeps
nothing and asks the site every time; for browsers the two work together, as below.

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

   Without the second, browsers still see every picture, through Mattermost, and nothing is kept for
   them.

**To see that it works**, open a message with a GIF from another site in a browser, look at the GIF's
request in the browser's developer tools, and find `X-Matty-Picture: copy` in the answer. It is
missing when the picture came from Mattermost's proxy.

## GIPHY

The list **Sites to leave alone** starts with `giphy.com`. GIPHY's rules for apps that use its API
([Prohibited Integration Practices](https://developers.giphy.com/docs/)) say not to store its GIFs, not
to pass requests for them through a server, and to load them from the app itself. Matty's GIF search
uses that API with your key, so GIPHY's GIFs load as they did before, unless you take the line out.
GIPHY limits searches and other calls to its API; its documentation does not say that loading a GIF
counts as one.

Note that Mattermost's own image proxy, while it is on, passes GIPHY's GIFs through your server too: it
has no list of its own.

## What is kept, and for how long

- **GIF, PNG, JPEG and WebP**, up to 20 MB each, exactly as the site sent them. Not SVG, which can
  hold a script, and nothing else. A site that marks its pictures as private or not to be stored is
  taken at its word.
- **In** `<FileSettings.Directory>/ceo.villa.matty/kept-pictures/`, up to **Space for copies (GB)** (2)
  and 20,000 pictures. When either is full, the copies nobody has looked at for longest make room. New
  ones stop while the disk has less than 2 GiB free, or 5% of it if that is more. The files are named
  by a hash, and say the site's name but not the picture's address.
- **As long as the site says**, but at least an hour and at most 30 days; seven days if it says nothing.
  After that the copy is still shown while the site is asked, in the background, whether it is the
  same. If the site has no such picture any more, the copy goes. If it doesn't answer, the copy stays
  for 30 days more.
- **A copy nobody has looked at for 90 days** goes, and so do the copies from a site you add to the
  list.
- **Switching it off deletes every copy.**

A picture deleted at its site can therefore still be seen here until the copy is checked again. To be
rid of one at once, add its site to the list and save.

## What is sent where

The server asks whatever public web site a posted picture is on. So anybody who can post, or is signed
in, decides which sites it asks. The request carries `MattyPlugin (pictures; …)` and the address of
this project as its `User-Agent`, and nothing about who is looking, which server it is, or which message
the picture is in. The site sees this server's public address.

Matty and Mattermost ask your server for a picture with its address in the query
(`…/picture?url=…`), so your reverse proxy's access log has the addresses of the pictures people look
at, as it has with Mattermost's own image proxy.

What keeps this from being used against you is in
[Security posture](security.md#pictures-from-other-sites).

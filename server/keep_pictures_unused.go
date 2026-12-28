package main

import (
	"context"
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// A copy goes once no message shows its picture any more, whether somebody
// deleted the message or a cleanup did. Nothing notes which message a copy is
// of: a client asks for a picture by its address alone, and any number of
// messages can show the same one. So the messages are gone through, all of them,
// once a day: right after the night's cleanups (reportCleanups), or by itself
// on a day without any.
//
// What counts as showing a picture:
//
//   - its address in the text of a message, in an integration's card, or in an
//     older version of a message that still stands, which its author can look at;
//   - a link to a page whose preview has the picture;
//   - a link to a video or a GIF that an app has a picture of (picfetch.Uses);
//   - its address or such a link in a channel's header, banner or bookmark, in a
//     draft or in a message that is still to be sent.
//
// A copy that only deleted messages show goes at once. One that nothing shows is
// left alone for a day after somebody was last given it, as it can be in a
// message that is being written, or somewhere that is not in this list. A copy
// that goes too soon is no loss: whoever looks next has it fetched again.

const (
	// keptPicturesUnusedEvery is a little over a day, so that this waits for the
	// night's cleanups where there are any.
	keptPicturesUnusedEvery = 25 * time.Hour

	// keptPicturesUnusedTime is how long going through everything may take.
	keptPicturesUnusedTime = 3 * time.Hour

	// keptPictureShownElsewhere is how long a copy that nothing shows stays
	// after it was last given to anybody.
	keptPictureShownElsewhere = 24 * time.Hour

	// shownPage is how many rows of a table one statement goes through.
	shownPage = 2000

	// shownClocks is how far the clocks of the servers may be apart.
	shownClocks = 5 * time.Minute
)

// keptPicturesDropped is what went.
type keptPicturesDropped struct {
	Pictures int
	Bytes    int64
}

// shownTexts is where pictures are shown, as the database has it: shownSQL, but
// in a test.
type shownTexts interface {
	// previews hands over every page that a message linked to, with what its
	// preview shows.
	previews(ctx context.Context, each func(page, preview string)) error

	// messages hands over what may show a picture of every message there is, and
	// whether that still stands.
	messages(ctx context.Context, each func(text string, stands bool)) error

	// others are the same of everything that is not a message.
	others(ctx context.Context, each func(text string)) error

	// written are the messages written or changed since.
	written(ctx context.Context, since time.Time, each func(text string)) error
}

// shownCopy is a copy that is looked for.
type shownCopy struct {
	name  string
	key   string
	at    int64
	used  time.Time
	stays bool // shown by something that stands
	was   bool // or at least by a message that is deleted
}

// shownCopies are the copies by what a text names them with.
type shownCopies struct {
	all []*shownCopy

	// by the picture itself, and by the pages that show it in their previews
	pictures, pages map[picfetch.Use][]*shownCopy
}

func (s *shownCopies) preview(page, preview string) {
	var has []*shownCopy
	picfetch.UsesIn(preview, func(use picfetch.Use) { has = append(has, s.pictures[use]...) })
	if len(has) == 0 {
		return
	}
	use := picfetch.UseOf(page)
	for _, one := range has {
		if !slices.Contains(s.pages[use], one) {
			s.pages[use] = append(s.pages[use], one)
		}
	}
}

func (s *shownCopies) text(text string, stands bool) {
	picfetch.UsesIn(text, func(use picfetch.Use) {
		for _, of := range [][]*shownCopy{s.pictures[use], s.pages[use]} {
			for _, copied := range of {
				copied.stays, copied.was = copied.stays || stands, true
			}
		}
	})
}

// keptPicturesNow is every copy in dir.
func keptPicturesNow(dir string) (*shownCopies, error) {
	copies := &shownCopies{pictures: map[picfetch.Use][]*shownCopy{}, pages: map[picfetch.Use][]*shownCopy{}}
	pictures, err := scanPictures(dir)
	if os.IsNotExist(err) {
		return copies, nil
	}
	if err != nil {
		return nil, err
	}
	for _, picture := range pictures {
		header, err := keptHeaderAt(filepath.Join(dir, picture.name), picture.name)
		if err != nil {
			// Gone meanwhile, or the tidy's to remove.
			continue
		}
		one := &shownCopy{name: picture.name, key: header.Key, at: header.At, used: picture.used}
		copies.all = append(copies.all, one)
		for _, use := range header.uses() {
			copies.pictures[use] = append(copies.pictures[use], one)
		}
	}

	return copies, nil
}

// keptPicturesUnusedDue goes through the messages when that has not been done
// for a day.
func (p *Plugin) keptPicturesUnusedDue(ctx context.Context) {
	k := p.pictureKeeper()
	k.lock.Lock()
	due := k.lookedAt.IsZero() || k.now().Sub(k.lookedAt) >= keptPicturesUnusedEvery
	k.lock.Unlock()
	if due {
		_, _ = p.dropUnusedPictures(ctx)
	}
}

// dropUnusedPictures removes the copies of pictures that no message shows any
// more. When not everything could be gone through, nothing goes: what was not
// read may be what still shows a picture.
func (p *Plugin) dropUnusedPictures(ctx context.Context) (dropped keptPicturesDropped, err error) {
	k := p.pictureKeeper()

	// One at a time. Another that is under way may have begun before what this
	// one is for was deleted.
	select {
	case k.looking <- struct{}{}:
		defer func() { <-k.looking }()
	case <-ctx.Done():
		return dropped, ctx.Err()
	}

	k.lock.Lock()
	dir, client := k.path, k.client
	on := k.started && client != nil && dir != ""
	if on {
		k.lookedAt = k.now()
	}
	k.lock.Unlock()
	if !on {
		return dropped, nil
	}
	if _, postgres := p.databaseName(); !postgres {
		return dropped, nil
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			p.API.LogWarn("Could not look whether messages still show the kept pictures from other sites; none is removed until that works", "error", err.Error())
		}
	}()

	copies, err := keptPicturesNow(dir)
	if err != nil || len(copies.all) == 0 {
		return dropped, err
	}
	shown, err := k.shown(p)
	if err != nil {
		return dropped, err
	}
	if err := copies.lookFor(ctx, shown, k.now()); err != nil {
		return dropped, err
	}

	for _, one := range copies.all {
		if ctx.Err() != nil {
			break
		}
		if bytes, gone := k.dropUnused(client, dir, one); gone {
			dropped.Pictures++
			dropped.Bytes += bytes
		}
	}
	if dropped.Pictures > 0 {
		p.API.LogInfo("Removed the copies of pictures from other sites that no message shows any more", "pictures", dropped.Pictures, "bytes", dropped.Bytes)
	}

	return dropped, nil
}

// lookFor finds out what shows each copy.
func (s *shownCopies) lookFor(ctx context.Context, shown shownTexts, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, keptPicturesUnusedTime)
	defer cancel()

	if err := shown.previews(ctx, s.preview); err != nil {
		return err
	}
	if err := shown.messages(ctx, s.text); err != nil {
		return err
	}
	stands := func(text string) { s.text(text, true) }
	if err := shown.others(ctx, stands); err != nil {
		return err
	}

	// A message can have been written behind where this was in its way through
	// them, or taken the place of a draft.
	return shown.written(ctx, now.Add(-shownClocks), stands)
}

// dropUnused removes a copy that was looked for and that nothing shows, unless
// it was looked at, or is another one, since then.
func (k *pictureKeeper) dropUnused(client pictureFetcher, dir string, one *shownCopy) (bytes int64, gone bool) {
	if one.stays {
		return 0, false
	}

	k.writes.Lock()
	defer k.writes.Unlock()
	if !k.uses(client) {
		return 0, false
	}

	path := filepath.Join(dir, one.name)
	info, err := os.Lstat(path)
	if err != nil || !info.ModTime().Equal(one.used) {
		return 0, false
	}
	header, err := keptHeaderAt(path, one.name)
	if err != nil || header.Key != one.key || header.At != one.at {
		return 0, false
	}
	last := time.UnixMilli(one.at)
	if one.used.After(last) {
		last = one.used
	}
	if !one.was && k.now().Sub(last) < keptPictureShownElsewhere {
		return 0, false
	}
	if os.Remove(path) != nil {
		return 0, false
	}

	k.lock.Lock()
	defer k.lock.Unlock()
	k.entries--
	k.bytes -= info.Size()

	return info.Size(), true
}

// shownSQL reads them from Mattermost's database: one statement at a time, none
// of which goes through more than shownPage rows of the large tables, with a
// pause as long as it took after each. The columns are those of Mattermost 12.2;
// keep_pictures_e2e_test.go runs every statement against a real database.
type shownSQL struct {
	db    *lentDB
	pause func(ctx context.Context, wait time.Duration)
}

func (p *Plugin) shownSQL() (shownTexts, error) {
	db, err := p.mattermostDB()
	if err != nil {
		return nil, err
	}

	return &shownSQL{db: db, pause: func(ctx context.Context, wait time.Duration) {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
	}}, nil
}

// shownLinks is whether any of these columns can hold an address.
func shownLinks(columns ...string) string {
	links := ""
	for _, column := range columns {
		if links != "" {
			links += " OR "
		}
		links += column + " LIKE '%//%' OR " + column + " ILIKE '%www.%'"
	}

	return "(" + links + ")"
}

// pages runs a statement for one page after another, until one has no rows.
func (s *shownSQL) pages(ctx context.Context, page func() (rows int, err error)) error {
	for {
		start := time.Now()
		rows, err := page()
		if err != nil || rows == 0 {
			return err
		}
		s.pause(ctx, min(time.Since(start), time.Second))
	}
}

func (s *shownSQL) previews(ctx context.Context, each func(page, preview string)) error {
	last := int64(math.MinInt64)

	return s.pages(ctx, func() (rows int, err error) {
		err = s.db.query(ctx, func(row *sql.Rows) error {
			var page, preview string
			if err := row.Scan(&last, &page, &preview); err != nil {
				return err
			}
			rows++
			if preview != "" {
				each(page, preview)
			}

			return nil
		}, `WITH page AS (SELECT Hash, URL, Type, Data FROM LinkMetadata WHERE Hash > $1 ORDER BY Hash LIMIT $2)
SELECT Hash, COALESCE(URL, ''), CASE WHEN Type = 'opengraph' THEN COALESCE(Data::text, '') ELSE '' END
FROM page WHERE Type = 'opengraph' OR Hash = (SELECT max(Hash) FROM page) ORDER BY Hash`, last, shownPage)

		return rows, err
	})
}

func (s *shownSQL) messages(ctx context.Context, each func(text string, stands bool)) error {
	last := ""

	return s.pages(ctx, func() (rows int, err error) {
		err = s.db.query(ctx, func(row *sql.Rows) error {
			var message, props string
			var stands bool
			if err := row.Scan(&last, &message, &props, &stands); err != nil {
				return err
			}
			rows++
			each(message, stands)
			each(props, stands)

			return nil
		}, `WITH page AS (SELECT Id, Message, Props::text AS Props, DeleteAt, OriginalId FROM Posts WHERE Id > $1 ORDER BY Id LIMIT $2)
SELECT m.Id, COALESCE(m.Message, ''), COALESCE(m.Props, ''), COALESCE(m.DeleteAt, 0) = 0 OR
	(m.OriginalId <> '' AND EXISTS (SELECT 1 FROM Posts o WHERE o.Id = m.OriginalId AND COALESCE(o.DeleteAt, 0) = 0))
FROM page m WHERE `+shownLinks("m.Message", "m.Props")+` OR m.Id = (SELECT max(Id) FROM page) ORDER BY m.Id`, last, shownPage)

		return rows, err
	})
}

func (s *shownSQL) others(ctx context.Context, each func(text string)) error {
	for _, from := range []string{
		`SELECT Header AS A, BannerInfo::text AS B FROM Channels`,
		`SELECT LinkUrl AS A, ImageUrl AS B FROM ChannelBookmarks WHERE COALESCE(DeleteAt, 0) = 0`,
		`SELECT Message AS A, Props AS B FROM Drafts WHERE COALESCE(DeleteAt, 0) = 0`,
		`SELECT Message AS A, Props AS B FROM ScheduledPosts WHERE COALESCE(ProcessedAt, 0) = 0`,
		`SELECT Message AS A, '' AS B FROM TemporaryPosts`,
	} {
		if err := s.both(ctx, each, from); err != nil {
			return err
		}
	}

	return nil
}

func (s *shownSQL) written(ctx context.Context, since time.Time, each func(text string)) error {
	return s.both(ctx, each, `SELECT Message AS A, Props::text AS B FROM Posts WHERE UpdateAt >= $1 AND COALESCE(DeleteAt, 0) = 0`, since.UnixMilli())
}

// both hands over the two columns of what from selects, A and B.
func (s *shownSQL) both(ctx context.Context, each func(text string), from string, args ...any) error {
	return s.db.query(ctx, func(row *sql.Rows) error {
		var a, b string
		if err := row.Scan(&a, &b); err != nil {
			return err
		}
		each(a)
		each(b)

		return nil
	}, `SELECT COALESCE(A, ''), COALESCE(B, '') FROM (`+from+`) t WHERE `+shownLinks("A", "B"), args...)
}

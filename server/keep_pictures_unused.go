package main

import (
	"context"
	"database/sql"
	"errors"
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
//   - its address or such a link in a channel's header, purpose, banner or
//     bookmark, in a draft, in a message that is still to be sent, in the
//     announcement banner, or in what a person or a bot says of themselves.
//
// A copy that nothing shows is left alone for some hours after it was fetched or
// looked at, as it can be in a message that is being written, or somewhere that
// is not in this list. One that goes too soon is no loss: whoever looks next has
// it fetched again.
//
// Anybody can write any text, and any page can have any preview. So what is noted
// here is bounded by the number of copies and shownPages, a text is read once
// from its beginning to its end, whatever is in it, and past a bound a picture
// stays.

const (
	// keptPicturesUnusedEvery is a little over a day, so that this waits for the
	// night's cleanups where there are any.
	keptPicturesUnusedEvery = 25 * time.Hour

	// keptPicturesUnusedAgain is how long after its beginning a pass that never
	// ended is made up for: the plugin was killed in it, or another server is at
	// it. Less than a day, as the next night begins a day later.
	keptPicturesUnusedAgain = 20 * time.Hour

	// keptPicturesUnusedTime is how long going through everything may take.
	keptPicturesUnusedTime = 3 * time.Hour

	// keptPictureShownElsewhere is how long a copy that nothing shows stays after
	// it was fetched, or last looked at (markKeptPictureUsed).
	keptPictureShownElsewhere = 6 * time.Hour

	// shownPage is how many rows of a table one statement goes through, and
	// shownPreview the longest preview that is read. Mattermost has no limit for
	// the address of a preview's picture.
	shownPage    = 2000
	shownPreview = 64 << 10

	// shownPages is how many pages it is noted of what their previews show, and
	// shownByPage of how many pictures of one.
	shownPages  = 200_000
	shownByPage = 32

	// shownClocks is how far the clocks of the servers may be apart.
	shownClocks = 5 * time.Minute

	// kvPicturesPass is the last pass, a picturesPass.
	kvPicturesPass = "kept_pictures_pass"
)

var errPicturesPassCut = errors.New("the last look through the messages did not end, so the next one waits for a day after it")

// picturesPass is the last pass, noted as it begins, so that one that brings the
// plugin down is not begun again at once.
type picturesPass struct {
	Began int64 `json:"began"`
	Ended bool  `json:"ended"`
}

// keptPicturesDropped is what went.
type keptPicturesDropped struct {
	Pictures int
	Bytes    int64
}

// shownTexts is where pictures are shown, as the database has it: shownSQL, but
// in a test.
type shownTexts interface {
	// previews hands over every page that a message linked to, with the pictures
	// of its preview.
	previews(ctx context.Context, each func(page, pictures string)) error

	// messages hands over what may show a picture of every message that stands,
	// and of its older versions.
	messages(ctx context.Context, each func(text string)) error

	// others are the same of everything in the database that is not a message.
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
	names []*shownName
}

func (c *shownCopy) shown() bool {
	return slices.ContainsFunc(c.names, func(name *shownName) bool { return name.stands })
}

// shownName is one way in which texts name a picture. Any number of copies can
// have the same, as addresses that differ in a comma do, so what is found is
// noted here and not at each of them.
type shownName struct {
	stands bool
}

// shownPreviewed is a page that messages link to, and what its previews show.
type shownPreviewed struct {
	stands bool
	shows  []*shownName
}

// shownCopies are the copies by what a text names them with.
type shownCopies struct {
	all []*shownCopy

	// by the picture itself, and by the pages that show it in their previews
	pictures map[picfetch.Use]*shownName
	pages    map[picfetch.Use]*shownPreviewed

	// wanted is how many of those that were not found yet have each quick hash.
	wanted map[uint64]int
}

func newShownCopies() *shownCopies {
	return &shownCopies{pictures: map[picfetch.Use]*shownName{}, pages: map[picfetch.Use]*shownPreviewed{}, wanted: map[uint64]int{}}
}

func (s *shownCopies) add(one *shownCopy, uses []picfetch.Use) {
	for _, use := range uses {
		name := s.pictures[use]
		if name == nil {
			name = &shownName{}
			s.pictures[use] = name
			s.wanted[use.Quick()]++
		}
		one.names = append(one.names, name)
	}
	s.all = append(s.all, one)
}

func (s *shownCopies) wants(quick uint64) bool { return s.wanted[quick] > 0 }

// found is that one of the names, or a page, was found, and is not looked for any
// more.
func (s *shownCopies) found(use picfetch.Use) {
	if s.wanted[use.Quick()]--; s.wanted[use.Quick()] == 0 {
		delete(s.wanted, use.Quick())
	}
}

// preview notes what the preview of a page shows. What there is no room to note
// stays, as if a message showed it.
func (s *shownCopies) preview(page, pictures string) {
	if len(pictures) > shownPreview {
		return
	}
	use := picfetch.UseOf(page)
	picfetch.UsesIn(pictures, s.wants, func(of picfetch.Use) {
		name := s.pictures[of]
		if name == nil || name.stands {
			return
		}
		on := s.pages[use]
		if on == nil {
			if len(s.pages) >= shownPages {
				name.stands = true
				s.found(of)
				return
			}
			on = &shownPreviewed{}
			s.pages[use] = on
			s.wanted[use.Quick()]++
		}
		switch {
		case slices.Contains(on.shows, name):
		case len(on.shows) >= shownByPage:
			name.stands = true
			s.found(of)
		default:
			on.shows = append(on.shows, name)
		}
	})
}

// text notes what a text shows that stands.
func (s *shownCopies) text(text string) {
	picfetch.UsesIn(text, s.wants, func(use picfetch.Use) {
		if name := s.pictures[use]; name != nil && !name.stands {
			name.stands = true
			s.found(use)
		}
		if page := s.pages[use]; page != nil && !page.stands {
			page.stands = true
			s.found(use)
		}
	})
}

// settle carries over what the pages that were found show.
func (s *shownCopies) settle() {
	for _, page := range s.pages {
		if page.stands {
			for _, name := range page.shows {
				name.stands = true
			}
		}
	}
}

// keptPicturesNow is every copy there is.
func keptPicturesNow(at keptPlace) (*shownCopies, error) {
	copies := newShownCopies()
	pictures, err := scanPictures(at.dir)
	if os.IsNotExist(err) {
		return copies, nil
	}
	if err != nil {
		return nil, err
	}
	for _, picture := range pictures {
		header, err := keptHeaderAt(at.names, filepath.Join(at.dir, picture.name), picture.name)
		if err != nil {
			// Gone meanwhile, or the tidy's to remove.
			continue
		}
		copies.add(&shownCopy{name: picture.name, key: header.Key, at: header.At, used: picture.used}, header.uses())
	}

	return copies, nil
}

// keptPicturesUnusedDue goes through the messages when that has not been done
// for a day.
func (p *Plugin) keptPicturesUnusedDue(ctx context.Context) {
	k := p.pictureKeeper()
	if client, _ := k.inUse(); client == nil {
		return
	}
	last, err := p.lastPicturesPass()
	if err != nil || last.within(k.now(), keptPicturesUnusedEvery) {
		return
	}
	_, _ = p.dropUnusedPictures(ctx)
}

// lastPicturesPass is the last pass there was, or none.
func (p *Plugin) lastPicturesPass() (last picturesPass, err error) {
	_, err = p.readHistoryJSON(kvPicturesPass, &last)

	return last, err
}

// within is whether it began so recently, and not in what is still to come, as
// by a clock that was ahead.
func (l picturesPass) within(now time.Time, limit time.Duration) bool {
	since := now.Sub(time.UnixMilli(l.Began))

	return since >= 0 && since < limit
}

// inUse is what fetches and where to, or nil while there are no copies to look
// for.
func (k *pictureKeeper) inUse() (client pictureFetcher, at keptPlace) {
	k.lock.Lock()
	defer k.lock.Unlock()
	if !k.started || k.path == "" || k.names == nil {
		return nil, keptPlace{}
	}

	return k.client, keptPlace{dir: k.path, names: k.names}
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

	client, at := k.inUse()
	if client == nil {
		return dropped, nil
	}
	if _, postgres := p.databaseName(); !postgres {
		return dropped, nil
	}

	copies, err := keptPicturesNow(at)
	if err == nil && len(copies.all) == 0 {
		return dropped, nil
	}
	if err == nil {
		err = p.beginPicturesPass()
	}
	if err == nil {
		// Not deferred: a pass that ends in a panic has not ended.
		err = p.lookForPictures(ctx, copies)
		p.endPicturesPass(ctx, err)
	}
	if err != nil {
		if !stopsPicturesPass(ctx, err) {
			p.API.LogWarn("Could not look whether messages still show the kept pictures from other sites; none is removed until that works", "error", err.Error())
		}

		return dropped, err
	}

	for _, one := range copies.all {
		if ctx.Err() != nil {
			break
		}
		if bytes, gone := k.dropUnused(client, at, one); gone {
			dropped.Pictures++
			dropped.Bytes += bytes
		}
	}
	if dropped.Pictures > 0 {
		p.API.LogInfo("Removed the copies of pictures from other sites that no message shows any more", "pictures", dropped.Pictures, "bytes", dropped.Bytes)
	}

	return dropped, nil
}

func (p *Plugin) beginPicturesPass() error {
	now := p.pictureKeeper().now()
	last, err := p.lastPicturesPass()
	if err != nil {
		return err
	}
	if !last.Ended && last.within(now, keptPicturesUnusedAgain) {
		return errPicturesPassCut
	}

	return p.writeHistoryJSON(kvPicturesPass, picturesPass{Began: now.UnixMilli()})
}

// endPicturesPass notes that a pass ended, whatever came of it. One that the
// plugin's end cut off is forgotten: the next start makes up for it.
func (p *Plugin) endPicturesPass(ctx context.Context, err error) {
	last, readErr := p.lastPicturesPass()
	if readErr != nil {
		return
	}
	last.Ended = true
	if err != nil && stopsPicturesPass(ctx, err) {
		last = picturesPass{Ended: true}
	}
	_ = p.writeHistoryJSON(kvPicturesPass, last)
}

// stopsPicturesPass is whether it was the plugin's end that ended a pass.
func stopsPicturesPass(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, errLentOver) || errors.Is(err, context.Canceled)
}

// lookForPictures finds out what still shows each copy.
func (p *Plugin) lookForPictures(ctx context.Context, copies *shownCopies) error {
	k := p.pictureKeeper()
	shown, err := k.shown(p)
	if err != nil {
		return err
	}
	began := k.now()
	ctx, cancel := context.WithTimeout(ctx, keptPicturesUnusedTime)
	defer cancel()

	if err := shown.previews(ctx, copies.preview); err != nil {
		return err
	}
	if err := shown.messages(ctx, copies.text); err != nil {
		return err
	}
	if err := shown.others(ctx, copies.text); err != nil {
		return err
	}
	if cfg := p.API.GetConfig(); cfg != nil && cfg.AnnouncementSettings.BannerText != nil {
		copies.text(*cfg.AnnouncementSettings.BannerText)
	}

	// A message can have been written behind where this was in its way through
	// them, or taken the place of a draft.
	if err := shown.written(ctx, began.Add(-shownClocks), copies.text); err != nil {
		return err
	}
	copies.settle()

	return nil
}

// dropUnused removes a copy that was looked for and that nothing shows, unless
// it was looked at, or is another one, since then.
func (k *pictureKeeper) dropUnused(client pictureFetcher, at keptPlace, one *shownCopy) (bytes int64, gone bool) {
	if one.shown() {
		return 0, false
	}

	k.writes.Lock()
	defer k.writes.Unlock()
	if !k.uses(client) {
		return 0, false
	}

	path := filepath.Join(at.dir, one.name)
	info, err := os.Lstat(path)
	if err != nil || !info.ModTime().Equal(one.used) {
		return 0, false
	}
	header, err := keptHeaderAt(at.names, path, one.name)
	if err != nil || header.Key != one.key || header.At != one.at {
		return 0, false
	}
	last := time.UnixMilli(one.at)
	if one.used.After(last) {
		last = one.used
	}
	if k.now().Sub(last) < keptPictureShownElsewhere || os.Remove(path) != nil {
		return 0, false
	}

	k.lock.Lock()
	defer k.lock.Unlock()
	k.entries--
	k.bytes -= info.Size()

	return info.Size(), true
}

// shownSQL reads them from Mattermost's database, one statement at a time. Of the
// messages and the previews, which there can be millions of, none goes through
// more than shownPage, and after each comes a pause as long as it took, a second
// at most.
//
// A page's rows are found by their ids alone, before anything else is read of
// them, and come in no order: what PostgreSQL puts aside to sort, or to use
// twice, it writes to the disk in full, and a few rows can be gigabytes.
//
// The columns are those of Mattermost 12.2; keep_pictures_e2e_test.go runs every
// statement against a real database.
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

// shownLinks is whether any of these columns can hold an address: something with
// "//" in it, as it is or as it stands inside another address, or a "www.".
func shownLinks(columns ...string) string {
	links := ""
	for _, column := range columns {
		if links != "" {
			links += " OR "
		}
		links += column + " LIKE '%//%' OR " + column + " ~* '2F%(25)*2F|www[0-9]{0,3}[.]'"
	}

	return "(" + links + ")"
}

// shownPagesOf goes through a table by its key, one page after another: last is
// the last key of the page that begins after one, and rows reads that page.
func shownPagesOf[Key any](ctx context.Context, s *shownSQL, after Key, last string, rows func(after, last Key) error) error {
	for {
		start := time.Now()
		var until sql.Null[Key]
		if err := s.db.query(ctx, func(row *sql.Rows) error { return row.Scan(&until) }, last, after, shownPage); err != nil || !until.Valid {
			return err
		}
		if err := rows(after, until.V); err != nil {
			return err
		}
		after = until.V
		s.pause(ctx, min(time.Since(start), time.Second))
	}
}

func (s *shownSQL) previews(ctx context.Context, each func(page, pictures string)) error {
	return shownPagesOf(ctx, s, int64(math.MinInt64),
		`SELECT max(Hash) FROM (SELECT Hash FROM LinkMetadata WHERE Hash > $1 ORDER BY Hash LIMIT $2) page`,
		func(after, last int64) error {
			return s.db.query(ctx, func(row *sql.Rows) error {
				var page, pictures string
				if err := row.Scan(&page, &pictures); err != nil {
					return err
				}
				each(page, pictures)

				return nil
			}, `SELECT URL, Pictures FROM (
	SELECT URL, (Data->'images')::text AS Pictures FROM LinkMetadata
	WHERE Hash > $1 AND Hash <= $2 AND Type = 'opengraph' AND pg_column_size(Data) <= $3
) preview WHERE URL IS NOT NULL AND length(Pictures) <= $3`, after, last, shownPreview)
		})
}

func (s *shownSQL) messages(ctx context.Context, each func(text string)) error {
	return shownPagesOf(ctx, s, "",
		`SELECT max(Id) FROM (SELECT Id FROM Posts WHERE Id > $1 ORDER BY Id LIMIT $2) page`,
		func(after, last string) error {
			return s.both(ctx, each, `SELECT m.Message AS A, m.Props::text AS B FROM Posts m WHERE m.Id > $1 AND m.Id <= $2 AND (COALESCE(m.DeleteAt, 0) = 0
	OR (m.OriginalId <> '' AND EXISTS (SELECT 1 FROM Posts o WHERE o.Id = m.OriginalId AND COALESCE(o.DeleteAt, 0) = 0)))`, after, last)
		})
}

func (s *shownSQL) others(ctx context.Context, each func(text string)) error {
	for _, from := range []string{
		`SELECT concat_ws(' ', Header, Purpose) AS A, BannerInfo::text AS B FROM Channels`,
		`SELECT LinkUrl AS A, ImageUrl AS B FROM ChannelBookmarks WHERE COALESCE(DeleteAt, 0) = 0`,
		`SELECT Message AS A, Props AS B FROM Drafts WHERE COALESCE(DeleteAt, 0) = 0`,
		// With those that could not be sent: their authors still see them.
		`SELECT Message AS A, Props AS B FROM ScheduledPosts`,
		`SELECT Message AS A, '' AS B FROM TemporaryPosts`,
		`SELECT Position AS A, '' AS B FROM Users`,
		`SELECT Description AS A, '' AS B FROM Bots`,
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

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Removing deleted messages from Mattermost's own tables with SQL, because the
// plugin API has no call that removes a message for good. The only other place
// in this plugin that writes to those tables with SQL is the end of a stream's
// chat (stream_chat_end.go), which goes through the same connection.
//
// What Mattermost's own permanent delete removes with a message goes with it
// here (purgeByPost), and what it leaves behind as well: "saved message"
// marks, translations and properties. Some of those tables came with one
// version of Mattermost or another, so only the ones that are there are
// touched.
//
// There are no transactions here (lent_db.go says why): a step is one message to
// the database, which is carried out whole or not at all, whatever becomes of
// the plugin meanwhile.
//
// A batch locks its messages, holds them to every rule again, and removes them
// with all that hangs on them but their file records and their older versions.
// The records stay, marked deleted, as the list of the files still to be taken
// off the disk, and go once their files are gone. The versions are rows of their
// own, marked deleted while their message stands. They come after the messages,
// 200 at a time like those: a message that a program keeps editing may have any
// number. Wherever a run ends, the next one finds what is left.
//
// The rules, purgeMayGo: a message goes only when it is marked deleted, was
// deleted before the cutoff, is not pinned, and no message of its thread that
// is marked deleted is pinned or under review (Mattermost Enterprise's content
// flagging hides a reported message by deleting it, and may bring it back). A
// pinned message that still stands keeps itself, not what was deleted beside
// it. A thread's first message goes only when nothing is left under it. An older
// version goes when its message is gone, never before.

const (
	// purgeLimits are how long a step may take, and how long it may wait for
	// somebody else's lock. That is well under the second after which PostgreSQL
	// looks whether two of them wait for each other, and then fails one, which
	// may be Mattermost's: with steps that take a fraction of that second, it
	// finds none. Both limits end with the step.
	purgeLimits = "SET LOCAL statement_timeout = '60s'; SET LOCAL lock_timeout = '400ms'; "

	// purgeReadLimits are those of a step that only reads. It holds nobody up,
	// but may have millions of rows to pass by.
	purgeReadLimits = "SET LOCAL transaction_read_only = on; SET LOCAL statement_timeout = '300s'; SET LOCAL lock_timeout = '5s'; "

	// purgeAnyTime is the cutoff for what is left of messages that are gone: they
	// were kept for their days.
	purgeAnyTime = math.MaxInt64

	// purgeOutlookTime is how long the count of what waits may take: somebody
	// is looking at the card.
	purgeOutlookTime = time.Minute

	// purgeMessageGone is when the file records of a message that is gone say
	// they were deleted: longer ago than any number of days, so that the files
	// go whatever the setting says by then.
	purgeMessageGone = 1

	// purgeLeftoversAtOnce is how many leftover rows one statement removes.
	purgeLeftoversAtOnce = 5000
)

// purgeKind is what a pass goes through.
type purgeKind int

const (
	// purgeReplies are deleted replies; they go first, so that nothing is
	// left under a thread's first message.
	purgeReplies purgeKind = iota

	// purgeRoots are deleted messages that are no reply.
	purgeRoots

	// purgeVersions are older versions of an edited message that itself is
	// gone from the database.
	purgeVersions

	// purgeFiles are deleted file records that belong to no message, or to
	// one that is gone from the database, a moment ago or long since.
	purgeFiles
)

// purgeRow is a row a pass has come to: when it was deleted, and its id.
type purgeRow struct {
	DeleteAt int64
	ID       string
}

// purgeBatch is what one step removed, or, of the files, what was taken off the
// disk after it: Records are the file records, Files the files and Bytes their
// size.
type purgeBatch struct {
	Messages int
	Replies  int
	Versions int

	Records int
	Files   int
	Bytes   int64
}

// purgeOutlook is what waits.
type purgeOutlook struct {
	// Deleted are all messages marked deleted, Due the ones a run now would
	// remove, and Kept the ones that stay: for a pinned message, Pinned of
	// which are pinned themselves, for one under review, or for a reply under
	// them that still stands.
	Deleted int
	Due     int
	Kept    int
	Pinned  int
}

// purgeDrop takes a file off the disk, and is how many bytes that freed. A
// file that is not there is no error.
type purgeDrop func(path string) (int64, bool, error)

// purgeStore is the database as a run sees it.
type purgeStore interface {
	// page is the next rows of a kind deleted before the cutoff, oldest
	// deletion first, after the given one, whether or not they may go.
	page(ctx context.Context, kind purgeKind, cutoff int64, after purgeRow, limit int) ([]purgeRow, error)

	// remove removes those of the messages or versions that may go and that
	// nobody else is changing, with everything that hangs on them, or no row
	// at all. Only their file records stay, marked deleted long ago, for filesOf,
	// and their versions, for a pass of their own.
	remove(ctx context.Context, kind purgeKind, cutoff int64, ids []string) (purgeBatch, error)

	// filesOf are those of the file records that may go. Of their paths, one
	// that any other record names, whatever becomes of that, is left out: the
	// file goes with the last of them.
	filesOf(ctx context.Context, cutoff int64, ids []string) ([]historyFile, error)

	// forget removes those of the file records that may go and that nobody else
	// is changing, and is how many.
	forget(ctx context.Context, cutoff int64, ids []string) (int, error)

	// leftovers removes some of the rows of a table (one of purgeByPost, by
	// its place in it) whose message is gone from the database, and is how
	// many.
	leftovers(ctx context.Context, table int) (int, error)

	// outlook is what waits.
	outlook(ctx context.Context, cutoff int64) (purgeOutlook, error)
}

// purgeTable is a table that has rows about messages, and how it names one.
type purgeTable struct {
	Name   string
	Column string

	// Only is what else says that a row is about a message.
	Only string

	// Leave is whether the table is left out of the search for leftovers: a
	// row there may be older than its message.
	Leave bool
}

var purgeByPost = []purgeTable{
	{Name: "Threads", Column: "PostId"},
	{Name: "ThreadMemberships", Column: "PostId"},
	{Name: "Reactions", Column: "PostId"},
	{Name: "PostAcknowledgements", Column: "PostId"},
	{Name: "PostsPriority", Column: "PostId"},
	{Name: "PersistentNotifications", Column: "PostId"},
	{Name: "PostReminders", Column: "PostId"},
	{Name: "Preferences", Column: "Name", Only: "Category = 'flagged_post'"},
	{Name: "Translations", Column: "ObjectId", Only: "ObjectType = 'post'"},
	{Name: "PropertyValues", Column: "TargetId", Only: "TargetType = 'post'", Leave: true},
	{Name: "TemporaryPosts", Column: "PostId", Leave: true},
	{Name: "ReadReceipts", Column: "PostId", Leave: true},
}

func (t purgeTable) and() string {
	if t.Only == "" {
		return ""
	}

	return " AND " + t.Only
}

// purgeSQL is the store over Mattermost's database.
type purgeSQL struct {
	db *lentDB

	// have are the tables that are there, by name, read once.
	have map[string]bool
}

func (p *Plugin) purgeSQLStore() (purgeStore, error) {
	db, err := p.mattermostDB()
	if err != nil {
		return nil, err
	}

	return &purgeSQL{db: db}, nil
}

// read hands each row that a query answers to scan.
//
// Limits and query are one message to the database. PostgreSQL carries
// out all that is in one as one transaction, with nothing left open after it.
// Such a message has no parameters, so the values stand in the statement: only
// numbers, and ids that the database gave, quoted (purgeList). What people wrote,
// the names of files among it, is never in one.
func (s *purgeSQL) read(ctx context.Context, query string, scan func(*sql.Rows) error) error {
	return s.db.do(ctx, func(ctx context.Context, conn lentConn, name string) error {
		return scanRows(ctx, conn, scan, name+purgeReadLimits+query)
	})
}

// purgeBusy is whether a step failed only because somebody else was at work on
// the same rows.
func purgeBusy(err error) bool {
	if failed := (*pq.Error)(nil); errors.As(err, &failed) {
		switch failed.Code.Name() {
		case "lock_not_available", "deadlock_detected", "serialization_failure":
			return true
		}
	}

	return false
}

// change runs a statement in the same way, and is how many rows it changed, or
// answered with.
func (s *purgeSQL) change(ctx context.Context, statement string) (int, error) {
	changed := int64(0)
	err := s.db.do(ctx, func(ctx context.Context, conn lentConn, name string) error {
		result, err := conn.ExecContext(ctx, name+purgeLimits+statement)
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()

		return err
	})

	return int(changed), err
}

// purgeList are ids as they stand between the brackets of an IN.
func purgeList(ids []string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = strings.TrimSpace(pq.QuoteLiteral(id))
	}

	return strings.Join(quoted, ", ")
}

// tables looks which tables this Mattermost has, of the ones that some versions
// do not.
func (s *purgeSQL) tables(ctx context.Context) error {
	if s.have != nil {
		return nil
	}
	names := []string{"('PropertyGroups')", "('ChannelBookmarks')"}
	for _, table := range slices.Concat(purgeByPost, chatByChannel) {
		if name := "('" + table.Name + "')"; !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	have := map[string]bool{}
	err := s.read(ctx, `SELECT t.Name, to_regclass(lower(t.Name)) IS NOT NULL FROM (VALUES `+strings.Join(names, ", ")+`) AS t (Name)`, func(rows *sql.Rows) error {
		var name string
		var there bool
		err := rows.Scan(&name, &there)
		have[name] = there

		return err
	})
	if err == nil {
		s.have = have
	}

	return err
}

// purgeThread is the thread a row of Posts is in.
func purgeThread(alias string) string {
	return "COALESCE(NULLIF(" + alias + ".RootId, ''), " + alias + ".Id)"
}

// held is whether a message that is marked deleted keeps itself and its thread
// in the database: it is pinned, or under review.
func (s *purgeSQL) held(alias string) string {
	held := "COALESCE(" + alias + ".IsPinned, false)"
	if s.have["PropertyValues"] && s.have["PropertyGroups"] {
		held = "(" + held + ` OR EXISTS (SELECT 1 FROM PropertyValues v JOIN PropertyGroups g ON g.Id = v.GroupId
		WHERE v.TargetId = ` + alias + `.Id AND v.TargetType = 'post' AND g.Name = 'content_flagging'))`
	}

	return held
}

// mayGo is whether the row p of Posts, or f of FileInfo, may be removed.
func (s *purgeSQL) mayGo(kind purgeKind, cutoff int64) string {
	before := strconv.FormatInt(cutoff, 10)
	switch kind {
	case purgeVersions:
		return `p.DeleteAt > 0 AND p.DeleteAt < ` + before + ` AND COALESCE(p.OriginalId, '') <> ''
	AND NOT EXISTS (SELECT 1 FROM Posts o WHERE o.Id = p.OriginalId)`

	case purgeFiles:
		may := `f.DeleteAt > 0 AND f.DeleteAt < ` + before + `
	AND (COALESCE(f.PostId, '') = '' OR NOT EXISTS (SELECT 1 FROM Posts o WHERE o.Id = f.PostId))`
		if s.have["ChannelBookmarks"] {
			may += `
	AND NOT EXISTS (SELECT 1 FROM ChannelBookmarks b WHERE b.FileInfoId = f.Id AND b.DeleteAt = 0)`
		}

		return may
	}

	held := `q.DeleteAt > 0 AND COALESCE(q.OriginalId, '') = '' AND ` + s.held("q")
	may := `p.DeleteAt > 0 AND p.DeleteAt < ` + before + ` AND COALESCE(p.OriginalId, '') = '' AND NOT COALESCE(p.IsPinned, false)
	AND NOT EXISTS (SELECT 1 FROM Posts q WHERE q.Id = ` + purgeThread("p") + ` AND ` + held + `)
	AND NOT EXISTS (SELECT 1 FROM Posts q WHERE q.RootId = ` + purgeThread("p") + ` AND ` + held + `)`
	if kind == purgeReplies {
		return may + `
	AND COALESCE(p.RootId, '') <> ''`
	}

	return may + `
	AND COALESCE(p.RootId, '') = ''
	AND NOT EXISTS (SELECT 1 FROM Posts r WHERE r.RootId = p.Id AND COALESCE(r.OriginalId, '') = '')`
}

// purgePageSQL reads by the index on DeleteAt alone, and leaves the rules to
// remove: over a large backlog the database may answer them for every deleted
// message at once, for each page. The columns stand bare in it, without
// COALESCE, of which the database expects next to no row and then reads and
// sorts the whole backlog for each page as well.
//
// Versions are the exception. Nearly all of them are of messages that stand, so
// the page passes those by, one look by the index on Id each: the LIMIT keeps the
// database from making anything else of it.
func purgePageSQL(kind purgeKind, cutoff int64, after purgeRow, limit int) string {
	const message = " AND (OriginalId = '' OR OriginalId IS NULL)"
	from, only := "Posts", ""
	switch kind {
	case purgeReplies:
		only = message + " AND RootId <> ''"
	case purgeRoots:
		only = message + " AND (RootId = '' OR RootId IS NULL)"
	case purgeVersions:
		only = " AND OriginalId <> '' AND (SELECT 1 FROM Posts o WHERE o.Id = Posts.OriginalId LIMIT 1) IS NULL"
	case purgeFiles:
		from = "FileInfo"
	}

	return fmt.Sprintf(`SELECT DeleteAt, Id FROM %s
WHERE DeleteAt > 0 AND DeleteAt < %d AND DeleteAt >= %d AND (DeleteAt > %d OR Id COLLATE "C" > %s)%s
ORDER BY DeleteAt, Id COLLATE "C"
LIMIT %d`, from, cutoff, after.DeleteAt, after.DeleteAt, purgeList([]string{after.ID}), only, limit)
}

func (s *purgeSQL) page(ctx context.Context, kind purgeKind, cutoff int64, after purgeRow, limit int) ([]purgeRow, error) {
	var page []purgeRow
	err := s.read(ctx, purgePageSQL(kind, cutoff, after, limit), func(rows *sql.Rows) error {
		var row purgeRow
		err := rows.Scan(&row.DeleteAt, &row.ID)
		page = append(page, row)

		return err
	})

	return page, err
}

var errPurgeChanged = errors.New("not every message was removed, so nothing of them was")

func (s *purgeSQL) remove(ctx context.Context, kind purgeKind, cutoff int64, ids []string) (purgeBatch, error) {
	if err := s.tables(ctx); err != nil || len(ids) == 0 {
		return purgeBatch{}, err
	}

	return s.removeAs(ctx, kind, cutoff, ids, s.mayGo(kind, cutoff))
}

// removeAs is remove, with the rule for what may go.
func (s *purgeSQL) removeAs(ctx context.Context, kind purgeKind, cutoff int64, ids []string, mayGo string) (purgeBatch, error) {
	gone, err := s.change(ctx, s.removeSQL(kind, cutoff, ids, mayGo))
	if failed := (*pq.Error)(nil); errors.As(err, &failed) && failed.Code.Name() == "division_by_zero" {
		return purgeBatch{}, errPurgeChanged
	}
	if err != nil {
		return purgeBatch{}, err
	}

	switch kind {
	case purgeVersions:
		return purgeBatch{Versions: gone}, nil
	case purgeReplies:
		return purgeBatch{Messages: gone, Replies: gone}, nil
	default:
		return purgeBatch{Messages: gone}, nil
	}
}

// removeSQL removes messages, or versions whose message is gone, with all that
// hangs on them, and answers with a row for each. It is one statement, so that
// all of it happens or nothing.
//
// A message that somebody else is changing is left for another night. Waiting
// for it while holding others is how two transactions come to wait for each
// other, and the one that fails may be Mattermost's.
func (s *purgeSQL) removeSQL(kind purgeKind, cutoff int64, ids []string, mayGo string) string {
	// The rules once more, in the words that delete, whatever went before.
	last := `COALESCE(p.OriginalId, '') = '' AND NOT COALESCE(p.IsPinned, false)`
	if kind == purgeVersions {
		last = `COALESCE(p.OriginalId, '') <> ''`
	}

	return `WITH may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE p.Id IN (` + purgeList(ids) + `) AND ` + mayGo + `
	FOR UPDATE OF p SKIP LOCKED
` + s.hangingSQL(purgeByPost) + `), records AS (
	UPDATE FileInfo SET DeleteAt = ` + strconv.Itoa(purgeMessageGone) + ` WHERE PostId IN (SELECT Id FROM may)
), gone AS (
	DELETE FROM Posts p WHERE p.DeleteAt > 0 AND p.DeleteAt < ` + strconv.FormatInt(cutoff, 10) + ` AND ` + last + ` AND p.Id IN (SELECT Id FROM may)
	RETURNING 1
), counts AS MATERIALIZED (
	SELECT (SELECT COUNT(*) FROM gone) AS Gone, (SELECT COUNT(*) FROM may) AS May
)
SELECT FROM counts, generate_series(1, Gone / (CASE WHEN Gone = May THEN 1 ELSE 0 END))`
}

// hangingSQL removes the rows of these tables that belong to what the part of
// the statement before it, may, has picked. It begins at the end of that part.
func (s *purgeSQL) hangingSQL(tables []purgeTable) string {
	var hanging strings.Builder
	for i, table := range tables {
		if s.have[table.Name] {
			fmt.Fprintf(&hanging, "), hanging%d AS (\n\tDELETE FROM %s WHERE %s IN (SELECT Id FROM may)%s\n", i, table.Name, table.Column, table.and())
		}
	}

	return hanging.String()
}

// filesOf reads the whole table of file records: Mattermost has no index on their
// paths.
func (s *purgeSQL) filesOf(ctx context.Context, cutoff int64, ids []string) ([]historyFile, error) {
	if err := s.tables(ctx); err != nil || len(ids) == 0 {
		return nil, err
	}

	var files []historyFile
	unnamed := func(column string) string {
		return `CASE WHEN EXISTS (SELECT 1 FROM named n WHERE m.` + column + ` IN (n.Path, n.ThumbnailPath, n.PreviewPath)) THEN '' ELSE COALESCE(m.` + column + `, '') END`
	}
	err := s.read(ctx, `WITH mine AS MATERIALIZED (
	SELECT f.Id, f.Path, f.ThumbnailPath, f.PreviewPath FROM FileInfo f
	WHERE f.Id IN (`+purgeList(ids)+`) AND `+s.mayGo(purgeFiles, cutoff)+`
), paths AS MATERIALIZED (
	SELECT Path FROM mine WHERE Path <> '' UNION SELECT ThumbnailPath FROM mine WHERE ThumbnailPath <> '' UNION SELECT PreviewPath FROM mine WHERE PreviewPath <> ''
), named AS MATERIALIZED (
	SELECT o.Path, o.ThumbnailPath, o.PreviewPath FROM FileInfo o
	WHERE (o.Path IN (SELECT Path FROM paths) OR o.ThumbnailPath IN (SELECT Path FROM paths) OR o.PreviewPath IN (SELECT Path FROM paths))
	AND o.Id NOT IN (SELECT Id FROM mine)
)
SELECT m.Id, `+unnamed("Path")+`, `+unnamed("ThumbnailPath")+`, `+unnamed("PreviewPath")+` FROM mine m ORDER BY m.Id`, func(rows *sql.Rows) error {
		var f historyFile
		err := rows.Scan(&f.ID, &f.Path, &f.Thumbnail, &f.Preview)
		files = append(files, f)

		return err
	})

	return files, err
}

func (s *purgeSQL) forget(ctx context.Context, cutoff int64, ids []string) (int, error) {
	if err := s.tables(ctx); err != nil || len(ids) == 0 {
		return 0, err
	}

	return s.change(ctx, `DELETE FROM FileInfo WHERE Id IN (
	SELECT f.Id FROM FileInfo f WHERE f.Id IN (`+purgeList(ids)+`) AND `+s.mayGo(purgeFiles, cutoff)+`
	FOR UPDATE OF f SKIP LOCKED)`)
}

// paths are the file, its thumbnail and its preview, the ones there are.
func (f historyFile) paths() []string {
	var paths []string
	for _, path := range []string{f.Path, f.Thumbnail, f.Preview} {
		if path != "" {
			paths = append(paths, path)
		}
	}

	return paths
}

func (s *purgeSQL) leftovers(ctx context.Context, at int) (int, error) {
	table := purgeByPost[at]
	if err := s.tables(ctx); err != nil || table.Leave || !s.have[table.Name] {
		return 0, err
	}
	gone, err := s.change(ctx, `DELETE FROM `+table.Name+` WHERE ctid = ANY (ARRAY(
	SELECT t.ctid FROM `+table.Name+` t
	WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.Id = t.`+table.Column+`)`+table.and()+`
	LIMIT `+strconv.Itoa(purgeLeftoversAtOnce)+`))`)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", table.Name, err)
	}

	return gone, nil
}

func (s *purgeSQL) outlook(ctx context.Context, cutoff int64) (purgeOutlook, error) {
	var out purgeOutlook
	if err := s.tables(ctx); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, purgeOutlookTime)
	defer cancel()
	before := strconv.FormatInt(cutoff, 10)
	err := s.read(ctx, `WITH held AS (
	SELECT DISTINCT `+purgeThread("q")+` AS Id
	FROM Posts q
	WHERE q.DeleteAt > 0 AND COALESCE(q.OriginalId, '') = '' AND `+s.held("q")+`
), under AS (
	SELECT r.RootId AS Id, BOOL_OR(r.DeleteAt = 0) AS Stands
	FROM Posts p
	JOIN Posts r ON r.RootId = p.Id
	WHERE p.DeleteAt > 0 AND (p.RootId = '' OR p.RootId IS NULL) AND (p.OriginalId = '' OR p.OriginalId IS NULL)
	AND (r.OriginalId = '' OR r.OriginalId IS NULL) AND (r.DeleteAt = 0 OR r.DeleteAt >= `+before+`)
	GROUP BY r.RootId
)
SELECT COUNT(*),
	COUNT(*) FILTER (WHERE h.Id IS NULL AND u.Id IS NULL AND p.DeleteAt < `+before+`),
	COUNT(*) FILTER (WHERE h.Id IS NOT NULL OR COALESCE(u.Stands, false)),
	COUNT(*) FILTER (WHERE COALESCE(p.IsPinned, false))
FROM Posts p
LEFT JOIN held h ON h.Id = `+purgeThread("p")+`
LEFT JOIN under u ON u.Id = p.Id
WHERE p.DeleteAt > 0 AND COALESCE(p.OriginalId, '') = ''`, func(rows *sql.Rows) error {
		return rows.Scan(&out.Deleted, &out.Due, &out.Kept, &out.Pinned)
	})

	return out, err
}

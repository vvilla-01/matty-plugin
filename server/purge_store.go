package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Removing deleted messages from Mattermost's own tables: the one place in
// this plugin that writes to them with SQL, because the plugin API has no
// call that removes a message for good.
//
// What Mattermost's own permanent delete removes with a message goes with it
// here (purgeByPost), and what it leaves behind as well: "saved message"
// marks, translations and properties. Some of those tables came with one
// version of Mattermost or another, so only the ones that are there are
// touched. Each batch is one transaction: its messages are locked and held to
// every rule again, and either all of a message goes or nothing. The files go
// off the disk at the very end of it, when the database has agreed to all the
// rest.
//
// The rules, purgeMayGo: a message goes only when it is marked deleted, was
// deleted before the cutoff, is not pinned, and no message of its thread that
// is marked deleted is pinned or under review (Mattermost Enterprise's content
// flagging hides a reported message by deleting it, and may bring it back). A
// pinned message that still stands keeps itself, not what was deleted beside
// it. A thread's first message goes only when nothing is left under it. The older
// versions of an edited message are rows of their own, marked deleted while the
// message stands: they go with their message, never before.

const (
	// purgeStatement is how long one statement may take, and purgeLock how
	// long it may wait for somebody else's. The plugin's connection to the
	// database cannot be told to stop in the middle of one.
	purgeStatement = "60s"
	purgeLock      = "5s"

	// purgeInAtOnce is how many ids one statement names.
	purgeInAtOnce = 1000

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
	// one that is gone from the database.
	purgeFiles
)

// purgeRow is a row a pass has come to: when it was deleted, and its id.
type purgeRow struct {
	DeleteAt int64
	ID       string
}

// purgeBatch is what one transaction removed.
type purgeBatch struct {
	Messages int
	Replies  int
	Versions int

	// Records are the file records, Files the files taken off the disk and
	// Bytes their size.
	Records int
	Files   int
	Bytes   int64

	// Stuck are the reasons why messages or file records stayed because a file
	// of theirs could not be removed, one for each.
	Stuck []string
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

	// remove removes those of the rows that may go and that nobody else is
	// changing, with everything that hangs on them, or no row at all. A nil
	// drop leaves the files where they are, and their records.
	remove(ctx context.Context, kind purgeKind, cutoff int64, ids []string, drop purgeDrop) (purgeBatch, error)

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

// purgeSQL is the store over Mattermost's database. begin starts a
// transaction, read-only or not.
type purgeSQL struct {
	begin func(ctx context.Context, readOnly bool) (*sql.Tx, error)

	// have are the tables that are there, by name, read once.
	have map[string]bool
}

func (p *Plugin) purgeSQLStore() (purgeStore, error) {
	db, err := p.mattermostDB()
	if err != nil {
		return nil, err
	}

	return &purgeSQL{begin: func(ctx context.Context, readOnly bool) (*sql.Tx, error) {
		return db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	}}, nil
}

// do runs f in a transaction with the time limits on it, and commits when f
// says so. The end of ctx ends no transaction by itself: the next statement
// under it fails, and one that is past them all is carried through.
func (s *purgeSQL) do(ctx context.Context, readOnly bool, f func(tx *sql.Tx) (bool, error)) error {
	tx, err := s.begin(context.WithoutCancel(ctx), readOnly)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, limit := range []string{"SET LOCAL statement_timeout = '" + purgeStatement + "'", "SET LOCAL lock_timeout = '" + purgeLock + "'"} {
		if _, err := tx.ExecContext(ctx, limit); err != nil {
			return err
		}
	}
	if s.have == nil {
		if s.have, err = purgeTables(ctx, tx); err != nil {
			return err
		}
	}

	commit, err := f(tx)
	if err != nil || !commit {
		return err
	}

	return tx.Commit()
}

// purgeTables are the tables this Mattermost has, of the ones that some
// versions do not.
func purgeTables(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	have := map[string]bool{}
	names := []string{"PropertyGroups", "ChannelBookmarks"}
	for _, table := range purgeByPost {
		names = append(names, table.Name)
	}
	for _, name := range names {
		there := false
		if err := tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, strings.ToLower(name)).Scan(&there); err != nil {
			return nil, err
		}
		have[name] = there
	}

	return have, nil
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

// mayGo is whether the row p of Posts, or f of FileInfo, may be removed: $1 is
// the cutoff.
func (s *purgeSQL) mayGo(kind purgeKind) string {
	switch kind {
	case purgeVersions:
		return `p.DeleteAt > 0 AND p.DeleteAt < $1 AND COALESCE(p.OriginalId, '') <> ''
	AND NOT EXISTS (SELECT 1 FROM Posts o WHERE o.Id = p.OriginalId)`

	case purgeFiles:
		may := `f.DeleteAt > 0 AND f.DeleteAt < $1
	AND (COALESCE(f.PostId, '') = '' OR NOT EXISTS (SELECT 1 FROM Posts o WHERE o.Id = f.PostId))`
		if s.have["ChannelBookmarks"] {
			may += `
	AND NOT EXISTS (SELECT 1 FROM ChannelBookmarks b WHERE b.FileInfoId = f.Id AND b.DeleteAt = 0)`
		}

		return may
	}

	held := `q.DeleteAt > 0 AND COALESCE(q.OriginalId, '') = '' AND ` + s.held("q")
	may := `p.DeleteAt > 0 AND p.DeleteAt < $1 AND COALESCE(p.OriginalId, '') = '' AND NOT COALESCE(p.IsPinned, false)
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
func purgePageSQL(kind purgeKind) string {
	const message = " AND (OriginalId = '' OR OriginalId IS NULL)"
	from, only := "Posts", ""
	switch kind {
	case purgeReplies:
		only = message + " AND RootId <> ''"
	case purgeRoots:
		only = message + " AND (RootId = '' OR RootId IS NULL)"
	case purgeVersions:
		only = " AND OriginalId <> ''"
	case purgeFiles:
		from = "FileInfo"
	}

	return `SELECT DeleteAt, Id FROM ` + from + `
WHERE DeleteAt > 0 AND DeleteAt < $1 AND DeleteAt >= $2 AND (DeleteAt > $2 OR Id COLLATE "C" > $3)` + only + `
ORDER BY DeleteAt, Id COLLATE "C"
LIMIT $4`
}

func (s *purgeSQL) page(ctx context.Context, kind purgeKind, cutoff int64, after purgeRow, limit int) ([]purgeRow, error) {
	var page []purgeRow
	err := s.do(ctx, true, func(tx *sql.Tx) (bool, error) {
		rows, err := tx.QueryContext(ctx, purgePageSQL(kind), cutoff, after.DeleteAt, after.ID, limit)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var row purgeRow
			if err := rows.Scan(&row.DeleteAt, &row.ID); err != nil {
				return false, err
			}
			page = append(page, row)
		}

		return false, rows.Err()
	})

	return page, err
}

// purgeIDs are the ids a query answers.
func purgeIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}

	return ids, rows.Err()
}

// purgeExec runs a statement over ids, so many at once, and is how many rows it
// changed. The statement has %s where the ids go, and first are its parameters
// before them.
func purgeExec(ctx context.Context, tx *sql.Tx, statement string, ids []string, first ...any) (int, error) {
	changed := 0
	for len(ids) > 0 {
		some := ids[:min(len(ids), purgeInAtOnce)]
		ids = ids[len(some):]

		result, err := tx.ExecContext(ctx, fmt.Sprintf(statement, placeholders(len(first)+1, len(some))), append(append([]any{}, first...), stringArgs(some)...)...)
		if err != nil {
			return changed, err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return changed, err
		}
		changed += int(rows)
	}

	return changed, nil
}

var errPurgeChanged = errors.New("not every message was removed, so nothing of them was")

func (s *purgeSQL) remove(ctx context.Context, kind purgeKind, cutoff int64, ids []string, drop purgeDrop) (purgeBatch, error) {
	if kind == purgeFiles && drop == nil {
		return purgeBatch{}, nil
	}

	// A file is taken off the disk once, however many records name it and
	// however often the rows are tried.
	var gone purgeBatch
	tried := map[string]error{}
	once := func(path string) (bool, error) {
		if err, before := tried[path]; before {
			return false, err
		}
		freed, there, err := drop(path)
		tried[path] = err
		gone.Bytes += freed

		return there, err
	}
	if drop == nil {
		once = nil
	}

	// One that has a file that will not go stays in the database, or nothing
	// would know of the file any more: then all is taken back, and the others
	// go without it.
	for len(ids) > 0 {
		batch, stuck, err := s.removeOnce(ctx, kind, cutoff, ids, once)
		gone.Files += batch.Files
		if err != nil {
			return purgeBatch{Files: gone.Files, Bytes: gone.Bytes}, err
		}
		if len(stuck) == 0 {
			batch.Files, batch.Bytes, batch.Stuck = gone.Files, gone.Bytes, gone.Stuck
			return batch, nil
		}
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			reason, is := stuck[id]
			if is {
				gone.Stuck = append(gone.Stuck, reason)
			}

			return is
		})
	}

	return gone, nil
}

// removeOnce is one transaction. When it answers that rows are stuck, with the
// reason for each, it has changed nothing in the database.
func (s *purgeSQL) removeOnce(ctx context.Context, kind purgeKind, cutoff int64, ids []string, drop func(path string) (bool, error)) (purgeBatch, map[string]string, error) {
	var batch purgeBatch
	var stuck map[string]string
	err := s.do(ctx, false, func(tx *sql.Tx) (bool, error) {
		from, alias := "Posts", "p"
		if kind == purgeFiles {
			from, alias = "FileInfo", "f"
		}
		// A row that somebody else is changing is left for another night.
		// Waiting for it while holding others is how two transactions come to
		// wait for each other, and the one that fails may be Mattermost's.
		may, err := purgeIDs(ctx, tx, `SELECT `+alias+`.Id FROM `+from+` `+alias+`
WHERE `+alias+`.Id IN (`+placeholders(2, len(ids))+`) AND `+s.mayGo(kind)+`
FOR UPDATE OF `+alias+` SKIP LOCKED`, append([]any{cutoff}, stringArgs(ids)...)...)
		if err != nil || len(may) == 0 {
			return false, err
		}

		var files []historyFile
		if drop != nil {
			column := "PostId"
			if kind == purgeFiles {
				column = "Id"
			}
			if files, err = purgeFilesOf(ctx, tx, column, may); err != nil {
				return false, err
			}
		}
		if kind == purgeFiles {
			batch.Records, err = purgeExec(ctx, tx, `DELETE FROM FileInfo WHERE DeleteAt > 0 AND DeleteAt < $1 AND Id IN (%s)`, may, cutoff)
			if err == nil && batch.Records != len(may) {
				err = errPurgeChanged
			}
		} else {
			err = s.removePosts(ctx, tx, kind, cutoff, may, drop != nil, &batch)
		}
		if err != nil {
			return false, err
		}

		stuck, err = dropPurged(ctx, tx, files, drop, &batch, func(f historyFile) string {
			if kind == purgeFiles {
				return f.ID
			}

			return f.PostID
		})

		return len(stuck) == 0, err
	})

	return batch, stuck, err
}

// removePosts removes messages with all that hangs on them from the database.
// They are locked, and may go.
func (s *purgeSQL) removePosts(ctx context.Context, tx *sql.Tx, kind purgeKind, cutoff int64, ids []string, filesToo bool, batch *purgeBatch) error {
	// The older versions of these messages, and what is left of those of their
	// replies.
	var versions []string
	if kind != purgeVersions {
		in := placeholders(1, len(ids))
		var err error
		versions, err = purgeIDs(ctx, tx, `SELECT Id FROM Posts
WHERE DeleteAt > 0 AND COALESCE(OriginalId, '') <> '' AND (OriginalId IN (`+in+`) OR RootId IN (`+in+`))
FOR UPDATE SKIP LOCKED`, stringArgs(ids)...)
		if err != nil {
			return err
		}
	}
	all := append(append([]string{}, ids...), versions...)

	for _, table := range purgeByPost {
		if !s.have[table.Name] {
			continue
		}
		if _, err := purgeExec(ctx, tx, `DELETE FROM `+table.Name+` WHERE `+table.Column+` IN (%s)`+table.and(), all); err != nil {
			return fmt.Errorf("%s: %w", table.Name, err)
		}
	}

	var err error
	if filesToo {
		batch.Records, err = purgeExec(ctx, tx, `DELETE FROM FileInfo WHERE PostId IN (%s)`, ids)
	} else {
		// The files stay, and their records say where they are: marked
		// deleted, as Mattermost marks them.
		_, err = purgeExec(ctx, tx, `UPDATE FileInfo SET DeleteAt = $1, UpdateAt = $1 WHERE DeleteAt = 0 AND PostId IN (%s)`, ids, cutoff)
	}
	if err != nil {
		return fmt.Errorf("FileInfo: %w", err)
	}

	// The rules once more, in the words that delete.
	gone, err := purgeExec(ctx, tx, `DELETE FROM Posts WHERE DeleteAt > 0 AND COALESCE(OriginalId, '') <> '' AND Id IN (%s)`, versions)
	if err != nil {
		return err
	}
	batch.Versions = gone
	statement := `DELETE FROM Posts WHERE DeleteAt > 0 AND DeleteAt < $1 AND COALESCE(OriginalId, '') = '' AND NOT COALESCE(IsPinned, false) AND Id IN (%s)`
	if kind == purgeVersions {
		statement = `DELETE FROM Posts WHERE DeleteAt > 0 AND DeleteAt < $1 AND COALESCE(OriginalId, '') <> '' AND Id IN (%s)`
	}
	if gone, err = purgeExec(ctx, tx, statement, ids, cutoff); err != nil {
		return err
	}
	if gone != len(ids) || batch.Versions != len(versions) {
		return errPurgeChanged
	}

	switch kind {
	case purgeVersions:
		batch.Versions = gone
	case purgeReplies:
		batch.Messages, batch.Replies = gone, gone
	default:
		batch.Messages = gone
	}

	return nil
}

// purgeFilesOf are the file records with these values in a column.
func purgeFilesOf(ctx context.Context, tx *sql.Tx, column string, ids []string) ([]historyFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT Id, COALESCE(PostId, ''), COALESCE(Path, ''), COALESCE(ThumbnailPath, ''), COALESCE(PreviewPath, ''), COALESCE(Size, 0)
FROM FileInfo WHERE `+column+` IN (`+placeholders(1, len(ids))+`) ORDER BY Id`, stringArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var files []historyFile
	for rows.Next() {
		var f historyFile
		if err := rows.Scan(&f.ID, &f.PostID, &f.Path, &f.Thumbnail, &f.Preview, &f.Size); err != nil {
			return nil, err
		}
		files = append(files, f)
	}

	return files, rows.Err()
}

// dropPurged takes the files of records that this transaction has deleted off
// the disk, but not one that a record still in the database names, whatever
// becomes of that: it goes with the last. It answers whose files could not be
// removed, and why.
//
// The disk knows no way back, so it comes last: all that is left to do is to
// commit, and nothing stops it once the first file is gone.
func dropPurged(ctx context.Context, tx *sql.Tx, files []historyFile, drop func(path string) (bool, error), batch *purgeBatch, whose func(historyFile) string) (map[string]string, error) {
	var paths []string
	asked := map[string]bool{}
	for _, f := range files {
		for _, path := range f.paths() {
			if !asked[path] {
				asked[path] = true
				paths = append(paths, path)
			}
		}
	}
	used := map[string]bool{}
	for len(paths) > 0 {
		some := paths[:min(len(paths), purgeInAtOnce)]
		paths = paths[len(some):]
		if err := purgePathsNamed(ctx, tx, some, used); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	stuck := map[string]string{}
	for _, f := range files {
		for i, path := range f.paths() {
			if used[path] {
				continue
			}
			there, err := drop(path)
			if err != nil {
				if _, is := stuck[whose(f)]; !is {
					stuck[whose(f)] = fmt.Sprintf("The file %s could not be removed: %s", f.ID, purgeReason(err))
				}
				break
			}
			if there && i == 0 && f.Path != "" {
				batch.Files++
			}
		}
	}

	return stuck, nil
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

// purgePathsNamed notes which of the paths a file record in the database names.
// Mattermost has no index on them, so this reads the whole table.
func purgePathsNamed(ctx context.Context, tx *sql.Tx, paths []string, named map[string]bool) error {
	in := placeholders(1, len(paths))
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(Path, ''), COALESCE(ThumbnailPath, ''), COALESCE(PreviewPath, '')
FROM FileInfo
WHERE Path IN (`+in+`) OR ThumbnailPath IN (`+in+`) OR PreviewPath IN (`+in+`)`, stringArgs(paths)...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var f historyFile
		if err := rows.Scan(&f.Path, &f.Thumbnail, &f.Preview); err != nil {
			return err
		}
		for _, path := range f.paths() {
			named[path] = true
		}
	}

	return rows.Err()
}

func (s *purgeSQL) leftovers(ctx context.Context, at int) (int, error) {
	table := purgeByPost[at]
	gone := 0
	err := s.do(ctx, false, func(tx *sql.Tx) (bool, error) {
		if table.Leave || !s.have[table.Name] {
			return false, nil
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM `+table.Name+` WHERE ctid = ANY (ARRAY(
	SELECT t.ctid FROM `+table.Name+` t
	WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.Id = t.`+table.Column+`)`+table.and()+`
	LIMIT $1))`, purgeLeftoversAtOnce)
		if err != nil {
			return false, err
		}
		rows, err := result.RowsAffected()
		gone = int(rows)

		return true, err
	})
	if err != nil {
		return 0, fmt.Errorf("%s: %w", table.Name, err)
	}

	return gone, nil
}

func (s *purgeSQL) outlook(ctx context.Context, cutoff int64) (purgeOutlook, error) {
	var out purgeOutlook
	err := s.do(ctx, true, func(tx *sql.Tx) (bool, error) {
		return false, tx.QueryRowContext(ctx, `WITH held AS (
	SELECT DISTINCT `+purgeThread("q")+` AS Id
	FROM Posts q
	WHERE q.DeleteAt > 0 AND COALESCE(q.OriginalId, '') = '' AND `+s.held("q")+`
), under AS (
	SELECT r.RootId AS Id, BOOL_OR(r.DeleteAt = 0) AS Stands
	FROM Posts p
	JOIN Posts r ON r.RootId = p.Id
	WHERE p.DeleteAt > 0 AND (p.RootId = '' OR p.RootId IS NULL) AND (p.OriginalId = '' OR p.OriginalId IS NULL)
	AND (r.OriginalId = '' OR r.OriginalId IS NULL) AND (r.DeleteAt = 0 OR r.DeleteAt >= $1)
	GROUP BY r.RootId
)
SELECT COUNT(*),
	COUNT(*) FILTER (WHERE h.Id IS NULL AND u.Id IS NULL AND p.DeleteAt < $1),
	COUNT(*) FILTER (WHERE h.Id IS NOT NULL OR COALESCE(u.Stands, false)),
	COUNT(*) FILTER (WHERE COALESCE(p.IsPinned, false))
FROM Posts p
LEFT JOIN held h ON h.Id = `+purgeThread("p")+`
LEFT JOIN under u ON u.Id = p.Id
WHERE p.DeleteAt > 0 AND COALESCE(p.OriginalId, '') = ''`, cutoff).Scan(&out.Deleted, &out.Due, &out.Kept, &out.Pinned)
	})

	return out, err
}

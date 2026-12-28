package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
// every rule again, and either all of a message goes or nothing.
//
// The rules, purgeMayGo: a message goes only when it is marked deleted, was
// deleted before the cutoff, is not pinned, and no message of its thread that
// is marked deleted is pinned or under review (Mattermost Enterprise's content
// flagging hides a reported message by deleting it, and may bring it back). A
// thread's first message goes only when nothing is left under it. The older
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
	// of theirs could not be removed.
	Stuck []string
}

// purgeOutlook is what waits.
type purgeOutlook struct {
	// Deleted are all messages marked deleted, Due the ones a run now would
	// remove, and Kept the ones that stay for a pinned message, Pinned of
	// which are pinned themselves, or for one under review.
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

	// remove removes those of the rows that may go, with everything that
	// hangs on them, or nothing at all. A nil drop leaves the files where they
	// are, and their records.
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
// says so.
func (s *purgeSQL) do(ctx context.Context, readOnly bool, f func(tx *sql.Tx) (bool, error)) error {
	tx, err := s.begin(ctx, readOnly)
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
// message at once, for each page.
func purgePageSQL(kind purgeKind) string {
	from, only := "Posts", ""
	switch kind {
	case purgeReplies:
		only = " AND COALESCE(OriginalId, '') = '' AND COALESCE(RootId, '') <> ''"
	case purgeRoots:
		only = " AND COALESCE(OriginalId, '') = '' AND COALESCE(RootId, '') = ''"
	case purgeVersions:
		only = " AND COALESCE(OriginalId, '') <> ''"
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
	var batch purgeBatch
	if len(ids) == 0 || (kind == purgeFiles && drop == nil) {
		return batch, nil
	}

	err := s.do(ctx, false, func(tx *sql.Tx) (bool, error) {
		from, alias := "Posts", "p"
		if kind == purgeFiles {
			from, alias = "FileInfo", "f"
		}
		may, err := purgeIDs(ctx, tx, `SELECT `+alias+`.Id FROM `+from+` `+alias+`
WHERE `+alias+`.Id IN (`+placeholders(2, len(ids))+`) AND `+s.mayGo(kind)+`
ORDER BY `+alias+`.Id
FOR UPDATE OF `+alias, append([]any{cutoff}, stringArgs(ids)...)...)
		if err != nil || len(may) == 0 {
			return false, err
		}

		if kind == purgeFiles {
			return s.removeRecords(ctx, tx, may, drop, &batch)
		}

		return s.removePosts(ctx, tx, kind, cutoff, may, drop, &batch)
	})
	if err != nil {
		return purgeBatch{Files: batch.Files, Bytes: batch.Bytes, Stuck: batch.Stuck}, err
	}

	return batch, nil
}

// removeRecords removes file records that belong to no message, and their
// files. The records are locked, and may go.
func (s *purgeSQL) removeRecords(ctx context.Context, tx *sql.Tx, ids []string, drop purgeDrop, batch *purgeBatch) (bool, error) {
	files, err := purgeFilesOf(ctx, tx, "Id", ids)
	if err != nil {
		return false, err
	}
	stuck, err := dropPurged(ctx, tx, files, drop, batch, func(f historyFile) string { return f.ID })
	if err != nil {
		return false, err
	}
	batch.Records, err = purgeExec(ctx, tx, `DELETE FROM FileInfo WHERE DeleteAt > 0 AND Id IN (%s)`, purgeWithout(ids, stuck))

	return true, err
}

// removePosts removes messages with all that hangs on them. They are locked,
// and may go.
func (s *purgeSQL) removePosts(ctx context.Context, tx *sql.Tx, kind purgeKind, cutoff int64, ids []string, drop purgeDrop, batch *purgeBatch) (bool, error) {
	// The files first. One that stays on the disk keeps its message in the
	// database, or nothing would know of it any more.
	if drop != nil {
		files, err := purgeFilesOf(ctx, tx, "PostId", ids)
		if err != nil {
			return false, err
		}
		stuck, err := dropPurged(ctx, tx, files, drop, batch, func(f historyFile) string { return f.PostID })
		if err != nil {
			return false, err
		}
		if ids = purgeWithout(ids, stuck); len(ids) == 0 {
			return false, nil
		}
	}

	// The older versions of these messages, and what is left of those of their
	// replies.
	var versions []string
	if kind != purgeVersions {
		in := placeholders(1, len(ids))
		var err error
		versions, err = purgeIDs(ctx, tx, `SELECT Id FROM Posts WHERE DeleteAt > 0 AND OriginalId IN (`+in+`)
UNION
SELECT Id FROM Posts WHERE DeleteAt > 0 AND COALESCE(OriginalId, '') <> '' AND RootId IN (`+in+`)`, stringArgs(ids)...)
		if err != nil {
			return false, err
		}
	}
	all := append(append([]string{}, ids...), versions...)

	for _, table := range purgeByPost {
		if !s.have[table.Name] {
			continue
		}
		if _, err := purgeExec(ctx, tx, `DELETE FROM `+table.Name+` WHERE `+table.Column+` IN (%s)`+table.and(), all); err != nil {
			return false, fmt.Errorf("%s: %w", table.Name, err)
		}
	}

	var err error
	if drop != nil {
		batch.Records, err = purgeExec(ctx, tx, `DELETE FROM FileInfo WHERE PostId IN (%s)`, ids)
	} else {
		// The files stay, and their records say where they are: marked
		// deleted, as Mattermost marks them.
		_, err = purgeExec(ctx, tx, `UPDATE FileInfo SET DeleteAt = $1, UpdateAt = $1 WHERE DeleteAt = 0 AND PostId IN (%s)`, ids, cutoff)
	}
	if err != nil {
		return false, fmt.Errorf("FileInfo: %w", err)
	}

	// The rules once more, in the words that delete.
	gone, err := purgeExec(ctx, tx, `DELETE FROM Posts WHERE DeleteAt > 0 AND COALESCE(OriginalId, '') <> '' AND Id IN (%s)`, versions)
	if err != nil {
		return false, err
	}
	batch.Versions = gone
	statement := `DELETE FROM Posts WHERE DeleteAt > 0 AND DeleteAt < $1 AND COALESCE(OriginalId, '') = '' AND NOT COALESCE(IsPinned, false) AND Id IN (%s)`
	if kind == purgeVersions {
		statement = `DELETE FROM Posts WHERE DeleteAt > 0 AND DeleteAt < $1 AND COALESCE(OriginalId, '') <> '' AND Id IN (%s)`
	}
	if gone, err = purgeExec(ctx, tx, statement, ids, cutoff); err != nil {
		return false, err
	}
	if gone != len(ids) || batch.Versions != len(versions) {
		return false, errPurgeChanged
	}

	switch kind {
	case purgeVersions:
		batch.Versions = gone
	case purgeReplies:
		batch.Messages, batch.Replies = gone, gone
	default:
		batch.Messages = gone
	}

	return true, nil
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

// dropPurged takes the files of these records off the disk, but not one that
// any other record names, whatever becomes of that: it goes with the last. It
// is whose files could not be removed.
func dropPurged(ctx context.Context, tx *sql.Tx, files []historyFile, drop purgeDrop, batch *purgeBatch, whose func(historyFile) string) (map[string]bool, error) {
	stuck := map[string]bool{}
	for len(files) > 0 {
		some := files[:min(len(files), purgeInAtOnce)]
		files = files[len(some):]

		var paths, own []string
		asked := map[string]bool{}
		for _, f := range some {
			own = append(own, f.ID)
			for _, path := range f.paths() {
				if !asked[path] {
					asked[path] = true
					paths = append(paths, path)
				}
			}
		}
		if len(paths) == 0 {
			continue
		}

		used, err := purgePathsNamed(ctx, tx, paths, own)
		if err != nil {
			return nil, err
		}
		for _, f := range some {
			for i, path := range f.paths() {
				if used[path] {
					continue
				}
				freed, there, err := drop(path)
				if err != nil {
					stuck[whose(f)] = true
					batch.Stuck = append(batch.Stuck, fmt.Sprintf("The file %s could not be removed: %s", f.ID, purgeReason(err)))
					break
				}
				batch.Bytes += freed
				if there && i == 0 && f.Path != "" {
					batch.Files++
				}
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

// purgePathsNamed is which of the paths a file record other than those names.
// Mattermost has no index on them, so this reads the whole table.
func purgePathsNamed(ctx context.Context, tx *sql.Tx, paths, own []string) (map[string]bool, error) {
	in := placeholders(1, len(paths))
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(Path, ''), COALESCE(ThumbnailPath, ''), COALESCE(PreviewPath, '')
FROM FileInfo
WHERE (Path IN (`+in+`) OR ThumbnailPath IN (`+in+`) OR PreviewPath IN (`+in+`)) AND Id NOT IN (`+placeholders(len(paths)+1, len(own))+`)`,
		append(stringArgs(paths), stringArgs(own)...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	named := map[string]bool{}
	for rows.Next() {
		var f historyFile
		if err := rows.Scan(&f.Path, &f.Thumbnail, &f.Preview); err != nil {
			return nil, err
		}
		for _, path := range f.paths() {
			named[path] = true
		}
	}

	return named, rows.Err()
}

func purgeWithout(ids []string, out map[string]bool) []string {
	var left []string
	for _, id := range ids {
		if !out[id] {
			left = append(left, id)
		}
	}

	return left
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
)
SELECT COUNT(*),
	COUNT(*) FILTER (WHERE h.Id IS NULL AND p.DeleteAt < $1),
	COUNT(*) FILTER (WHERE h.Id IS NOT NULL),
	COUNT(*) FILTER (WHERE COALESCE(p.IsPinned, false))
FROM Posts p
LEFT JOIN held h ON h.Id = `+purgeThread("p")+`
WHERE p.DeleteAt > 0 AND COALESCE(p.OriginalId, '') = ''`, cutoff).Scan(&out.Deleted, &out.Due, &out.Kept, &out.Pinned)
	})

	return out, err
}

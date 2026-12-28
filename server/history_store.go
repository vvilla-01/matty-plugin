package main

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/driver"
)

// The cleanup's reads of Mattermost's own tables. The plugin API has no read
// of posts by age and no list of every private channel, so these go through
// Mattermost's own connection to the database, the plugin driver: on the
// master, inside a read-only transaction, every value a parameter. Nothing
// here writes; every delete goes through the plugin API's DeletePost, so
// Mattermost does its own tidying, caches and events.
//
// Ids are compared and ordered byte by byte (COLLATE "C"), as Go compares
// them, whatever the database's collation, so a cursor kept in the store and
// the order a page is read in always agree.
//
// PostgreSQL only: Mattermost runs on nothing else from 11 on, and the cleanup
// refuses to run on anything else (historyDatabaseProblem). The columns read
// are long-standing ones: Posts (Id, ChannelId, RootId, UserId, CreateAt,
// DeleteAt, IsPinned), Channels (Id, TeamId, Type, Name, DisplayName,
// DeleteAt), Teams (Id, Name, DeleteAt) and FileInfo (Id, PostId, Path,
// ThumbnailPath, PreviewPath, Size, DeleteAt). history_e2e_test.go runs
// every query against a real Mattermost database.

// historyChannel is a row of the Channels table and its team.
type historyChannel struct {
	ID           string
	Type         string
	Name         string
	DisplayName  string
	TeamName     string
	DeleteAt     int64
	TeamDeleteAt int64
}

// archived is a channel that is archived, or in a team that is: Mattermost
// refuses to delete a post there, and the cleanup leaves it alone.
func (c historyChannel) archived() bool {
	return c.DeleteAt != 0 || c.TeamDeleteAt != 0
}

func (c historyChannel) direct() bool {
	return c.Type == string(model.ChannelTypeDirect) || c.Type == string(model.ChannelTypeGroup)
}

// historyInScope is whether the values reach a channel at all. An archived
// channel in scope is still in scope: it is skipped and counted.
func historyInScope(c historyChannel, values historyValues) bool {
	if c.direct() {
		return values.DMs
	}
	if c.Type != string(model.ChannelTypeOpen) && c.Type != string(model.ChannelTypePrivate) {
		return false
	}

	switch values.Scope {
	case historyScopeListed:
		return historyIDSet(values.Channels)[c.ID]
	case historyScopeExcept:
		return !historyIDSet(values.Channels)[c.ID]
	default:
		return true
	}
}

// historyFile is a FileInfo row of a post that is about to go.
type historyFile struct {
	ID        string
	PostID    string
	Path      string
	Thumbnail string
	Preview   string
	Size      int64
}

// historyStore is every read the cleanup makes. historySQL is the one that
// runs; the tests use a table in memory (history_run_test.go), and the e2e
// test holds the two to the same answers.
type historyStore interface {
	// channels is every team channel, direct message and group message,
	// in the order of their ids.
	channels(ctx context.Context) ([]historyChannel, error)

	// resolveLine is the ids of the channels a team name and a channel name
	// (the names in the URL) name.
	resolveLine(ctx context.Context, team, channel string) ([]string, error)

	// oldPosts is a page of the channel's live posts older than the cutoff
	// and not pinned, oldest first, after the cursor (a CreateAt and an Id),
	// with each one's thread.
	oldPosts(ctx context.Context, channelID string, cutoff int64, after historyCursor, limit int) ([]historyPost, error)

	// threadRows are the rows of those threads the rules need: every live
	// post older than the cutoff or pinned, and one live post newer than the
	// cutoff and not pinned per thread that has one.
	threadRows(ctx context.Context, channelID string, cutoff int64, threads []string) ([]historyPost, error)

	// oldCount is how many live posts older than the cutoff and not pinned a
	// channel has: what an archived channel's skip leaves.
	oldCount(ctx context.Context, channelID string, cutoff int64) (int, error)

	// newestPost is the CreateAt of the newest live post on the server,
	// leaving out the posts of the user except (the plugin's bot), or 0 when
	// there is none.
	newestPost(ctx context.Context, except string) (int64, error)

	// recheck is a post read again right before its delete.
	recheck(ctx context.Context, step historyStep, cutoff int64) (historyRecheck, error)

	// files are the live FileInfo rows of the posts.
	files(ctx context.Context, postIDs []string) ([]historyFile, error)

	// pathsInUse is which of the paths a FileInfo row other than the given
	// ones names, as its file, thumbnail or preview, while that row belongs
	// to a live post, or to no post yet. It is one read for all the paths.
	pathsInUse(ctx context.Context, paths []string, own []string) (map[string]bool, error)
}

// historyCursor is where a pass is: a channel, and in it the CreateAt and the
// Id of the last post dealt with.
type historyCursor struct {
	Started  int64  `json:"started"`
	Channel  string `json:"channel"`
	CreateAt int64  `json:"createAt"`
	PostID   string `json:"postId"`
}

// historyQuerier is what the reads need of a connection: a read-only
// transaction in the plugin, a test's own transaction in the e2e test.
type historyQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// historySQL reads through open, which hands out a querier and what to call
// when done with it.
type historySQL struct {
	open func(ctx context.Context) (historyQuerier, func(), error)
}

// historyDB is the plugin's one handle on Mattermost's database, made when
// first needed: the master, through the plugin driver.
type historyDB struct {
	once sync.Once
	db   *sql.DB
}

var errHistoryNoDriver = errors.New("the plugin has no database driver")

// historySQLStore is the store that reads Mattermost's database for the
// cleanup.
func (p *Plugin) historySQLStore() (historyStore, error) {
	return p.mattermostSQL()
}

// mattermostDB is Mattermost's database, on the master.
func (p *Plugin) mattermostDB() (*sql.DB, error) {
	if p.Driver == nil {
		return nil, errHistoryNoDriver
	}

	h := p.historyState()
	h.database.once.Do(func() {
		h.database.db = sql.OpenDB(driver.NewConnector(p.Driver, true))
	})

	return h.database.db, nil
}

// mattermostSQL reads Mattermost's database: each read in a read-only
// transaction.
func (p *Plugin) mattermostSQL() (historySQL, error) {
	db, err := p.mattermostDB()
	if err != nil {
		return historySQL{}, err
	}

	return historySQL{open: func(ctx context.Context) (historyQuerier, func(), error) {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, nil, err
		}

		return tx, func() { _ = tx.Rollback() }, nil
	}}, nil
}

// query runs one read and hands each row to scan.
func (s historySQL) query(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
	q, done, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer done()

	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}

	return rows.Err()
}

// placeholders are $from, $from+1 … for n values: only the numbers are made
// here, every value is a parameter.
func placeholders(from, n int) string {
	marks := make([]string, n)
	for i := range marks {
		marks[i] = "$" + strconv.Itoa(from+i)
	}

	return strings.Join(marks, ", ")
}

func stringArgs(values []string) []any {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}

	return args
}

const historyChannelsSQL = `SELECT c.Id, c.Type, c.Name, c.DisplayName, c.DeleteAt,
	COALESCE(t.Name, ''), COALESCE(t.DeleteAt, 0)
FROM Channels c
LEFT JOIN Teams t ON t.Id = c.TeamId
WHERE c.Type IN ('O', 'P', 'D', 'G')
ORDER BY c.Id COLLATE "C"`

func (s historySQL) channels(ctx context.Context) ([]historyChannel, error) {
	var channels []historyChannel
	err := s.query(ctx, func(rows *sql.Rows) error {
		var c historyChannel
		if err := rows.Scan(&c.ID, &c.Type, &c.Name, &c.DisplayName, &c.DeleteAt, &c.TeamName, &c.TeamDeleteAt); err != nil {
			return err
		}
		channels = append(channels, c)

		return nil
	}, historyChannelsSQL)

	return channels, err
}

const historyResolveSQL = `SELECT c.Id
FROM Channels c
JOIN Teams t ON t.Id = c.TeamId
WHERE t.DeleteAt = 0 AND lower(t.Name) = lower($1) AND lower(c.Name) = lower($2)
ORDER BY c.Id COLLATE "C"`

func (s historySQL) resolveLine(ctx context.Context, team, channel string) ([]string, error) {
	var ids []string
	err := s.query(ctx, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)

		return nil
	}, historyResolveSQL, team, channel)

	return ids, err
}

const historyOldPostsSQL = `SELECT Id, COALESCE(RootId, ''), CreateAt
FROM Posts
WHERE ChannelId = $1 AND DeleteAt = 0 AND IsPinned = false AND CreateAt < $2
	AND (CreateAt > $3 OR (CreateAt = $3 AND Id COLLATE "C" > $4))
ORDER BY CreateAt, Id COLLATE "C"
LIMIT $5`

func (s historySQL) oldPosts(ctx context.Context, channelID string, cutoff int64, after historyCursor, limit int) ([]historyPost, error) {
	var posts []historyPost
	err := s.query(ctx, func(rows *sql.Rows) error {
		post := historyPost{ChannelID: channelID}
		if err := rows.Scan(&post.ID, &post.RootID, &post.CreateAt); err != nil {
			return err
		}
		posts = append(posts, post)

		return nil
	}, historyOldPostsSQL, channelID, cutoff, after.CreateAt, after.PostID, limit)

	return posts, err
}

// historyThreadRowsSQL is built for n threads: $1 the channel, $2 the
// cutoff, $3 on the thread ids.
func historyThreadRowsSQL(n int) string {
	in := placeholders(3, n)

	return `SELECT Id, COALESCE(RootId, ''), CreateAt, IsPinned
FROM Posts
WHERE ChannelId = $1 AND DeleteAt = 0 AND (CreateAt < $2 OR IsPinned = true)
	AND (Id IN (` + in + `) OR RootId IN (` + in + `))
UNION ALL
SELECT * FROM (
	SELECT DISTINCT ON (COALESCE(NULLIF(RootId, ''), Id)) Id, COALESCE(RootId, ''), CreateAt, IsPinned
	FROM Posts
	WHERE ChannelId = $1 AND DeleteAt = 0 AND CreateAt >= $2 AND IsPinned = false
		AND (Id IN (` + in + `) OR RootId IN (` + in + `))
	ORDER BY COALESCE(NULLIF(RootId, ''), Id), Id COLLATE "C"
) AS newer`
}

func (s historySQL) threadRows(ctx context.Context, channelID string, cutoff int64, threads []string) ([]historyPost, error) {
	if len(threads) == 0 {
		return nil, nil
	}

	var posts []historyPost
	args := append([]any{channelID, cutoff}, stringArgs(threads)...)
	err := s.query(ctx, func(rows *sql.Rows) error {
		post := historyPost{ChannelID: channelID}
		if err := rows.Scan(&post.ID, &post.RootID, &post.CreateAt, &post.Pinned); err != nil {
			return err
		}
		posts = append(posts, post)

		return nil
	}, historyThreadRowsSQL(len(threads)), args...)

	return posts, err
}

const historyOldCountSQL = `SELECT COUNT(*)
FROM Posts
WHERE ChannelId = $1 AND DeleteAt = 0 AND IsPinned = false AND CreateAt < $2`

func (s historySQL) oldCount(ctx context.Context, channelID string, cutoff int64) (int, error) {
	count := 0
	err := s.query(ctx, func(rows *sql.Rows) error {
		return rows.Scan(&count)
	}, historyOldCountSQL, channelID, cutoff)

	return count, err
}

const historyNewestPostSQL = `SELECT COALESCE(MAX(CreateAt), 0)
FROM Posts
WHERE DeleteAt = 0 AND UserId <> $1`

func (s historySQL) newestPost(ctx context.Context, except string) (int64, error) {
	newest := int64(0)
	err := s.query(ctx, func(rows *sql.Rows) error {
		return rows.Scan(&newest)
	}, historyNewestPostSQL, except)

	return newest, err
}

// historyRecheckSQL: $1 the post, $2 the cutoff, $3 its thread.
const historyRecheckSQL = `SELECT p.DeleteAt, p.IsPinned, p.CreateAt,
	EXISTS (SELECT 1 FROM Posts r WHERE r.RootId = $1 AND r.DeleteAt = 0 AND (r.CreateAt >= $2 OR r.IsPinned = true)),
	EXISTS (SELECT 1 FROM Posts q WHERE (q.Id = $3 OR q.RootId = $3) AND q.DeleteAt = 0 AND q.IsPinned = true)
FROM Posts p
WHERE p.Id = $1`

func (s historySQL) recheck(ctx context.Context, step historyStep, cutoff int64) (historyRecheck, error) {
	var now historyRecheck
	err := s.query(ctx, func(rows *sql.Rows) error {
		now.Found = true

		return rows.Scan(&now.DeleteAt, &now.Pinned, &now.CreateAt, &now.RepliesBlock, &now.ThreadPinned)
	}, historyRecheckSQL, step.PostID, cutoff, step.Thread)

	return now, err
}

func historyFilesSQL(n int) string {
	return `SELECT Id, PostId, COALESCE(Path, ''), COALESCE(ThumbnailPath, ''), COALESCE(PreviewPath, ''), COALESCE(Size, 0)
FROM FileInfo
WHERE DeleteAt = 0 AND PostId IN (` + placeholders(1, n) + `)
ORDER BY Id COLLATE "C"`
}

func (s historySQL) files(ctx context.Context, postIDs []string) ([]historyFile, error) {
	if len(postIDs) == 0 {
		return nil, nil
	}

	var files []historyFile
	err := s.query(ctx, func(rows *sql.Rows) error {
		var f historyFile
		if err := rows.Scan(&f.ID, &f.PostID, &f.Path, &f.Thumbnail, &f.Preview, &f.Size); err != nil {
			return err
		}
		files = append(files, f)

		return nil
	}, historyFilesSQL(len(postIDs)), stringArgs(postIDs)...)

	return files, err
}

// historyPathsInUseSQL is built for n paths and m of the deleted posts' own
// FileInfo ids: $1 on the paths, $n+1 on those ids. A row with no post yet
// (an upload not posted) counts as in use too. Mattermost has no index on
// the three path columns, so this reads the whole FileInfo table: once for
// all the paths.
func historyPathsInUseSQL(n, m int) string {
	in := placeholders(1, n)
	own := ""
	if m > 0 {
		own = ` AND f.Id NOT IN (` + placeholders(n+1, m) + `)`
	}

	return `SELECT COALESCE(f.Path, ''), COALESCE(f.ThumbnailPath, ''), COALESCE(f.PreviewPath, '')
FROM FileInfo f
LEFT JOIN Posts p ON p.Id = f.PostId
WHERE (f.Path IN (` + in + `) OR f.ThumbnailPath IN (` + in + `) OR f.PreviewPath IN (` + in + `))` + own + `
	AND ((p.Id IS NOT NULL AND p.DeleteAt = 0) OR (COALESCE(f.PostId, '') = '' AND f.DeleteAt = 0))`
}

func (s historySQL) pathsInUse(ctx context.Context, paths []string, own []string) (map[string]bool, error) {
	used := map[string]bool{}
	if len(paths) == 0 {
		return used, nil
	}

	asked := map[string]bool{}
	for _, path := range paths {
		asked[path] = true
	}

	err := s.query(ctx, func(rows *sql.Rows) error {
		var path, thumbnail, preview string
		if err := rows.Scan(&path, &thumbnail, &preview); err != nil {
			return err
		}
		for _, named := range []string{path, thumbnail, preview} {
			if asked[named] {
				used[named] = true
			}
		}

		return nil
	}, historyPathsInUseSQL(len(paths), len(own)), append(stringArgs(paths), stringArgs(own)...)...)

	return used, err
}

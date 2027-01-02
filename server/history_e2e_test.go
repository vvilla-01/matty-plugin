//go:build history_e2e

package main

// History cleanup's SQL against a real Mattermost database (PostgreSQL), which
// make check never runs. It needs the database's address:
//
//	MATTY_HISTORY_E2E_DSN='postgres://mmuser@localhost:5544/mattermost?sslmode=disable' \
//	  go test -tags history_e2e -count=1 -run HistoryE2E -v ./server/
//
// Nothing it does is kept. The first two work inside one transaction that is
// rolled back: the first makes temporary tables shaped exactly like Mattermost's
// Posts, Channels, Teams and FileInfo (PostgreSQL reads a temporary table
// before the real one of the same name), fills them with the same posts as
// history_run_test.go's town square, and holds every read of history_store.go
// to the in-memory table's answer. The second fills such a table, with its
// indexes, for what a late page reads. The third only reads: in a read-only
// transaction, it counts what a cleanup would delete in the real tables, and
// holds that to the same count over every row read into memory.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func historyE2EDatabase(t *testing.T) *sql.DB {
	t.Helper()

	dsn := os.Getenv("MATTY_HISTORY_E2E_DSN")
	if dsn == "" {
		t.Skip("set MATTY_HISTORY_E2E_DSN to a Mattermost PostgreSQL database")
	}

	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Ping())

	return db
}

// sqlOver is the SQL store reading through one transaction.
func sqlOver(tx *sql.Tx) historySQL {
	return historySQL{query: func(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
		return scanRows(ctx, tx, scan, query, args...)
	}}
}

// tempLike makes a temporary table shaped like Mattermost's table of the same
// name, for this transaction only.
func tempLike(t *testing.T, tx *sql.Tx, table string) {
	t.Helper()

	var real string
	require.NoError(t, tx.QueryRow(`SELECT to_regclass($1)::text`, table).Scan(&real))
	require.NotEmpty(t, real, "Mattermost's %s table", table)
	_, err := tx.Exec(fmt.Sprintf(`CREATE TEMP TABLE %s (LIKE %s INCLUDING DEFAULTS) ON COMMIT DROP`, table, real))
	require.NoError(t, err)
}

// insertRow adds a row to a temporary table: the values given, and a plain
// value for every other column that may not be empty and has no default.
func insertRow(t *testing.T, tx *sql.Tx, table string, values map[string]any) {
	t.Helper()

	rows, err := tx.Query(`SELECT column_name, data_type, udt_name FROM information_schema.columns
		WHERE table_schema = (SELECT nspname FROM pg_namespace WHERE oid = pg_my_temp_schema())
			AND table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL`, table)
	require.NoError(t, err)
	type column struct{ name, kind, udt string }
	var needed []column
	for rows.Next() {
		var c column
		require.NoError(t, rows.Scan(&c.name, &c.kind, &c.udt))
		needed = append(needed, c)
	}
	require.NoError(t, rows.Close())

	row := map[string]any{}
	for _, c := range needed {
		switch c.kind {
		case "character varying", "text", "character":
			row[c.name] = ""
		case "bigint", "integer", "smallint", "numeric", "real", "double precision":
			row[c.name] = 0
		case "boolean":
			row[c.name] = false
		case "json", "jsonb", "ARRAY":
			row[c.name] = "{}"
		case "USER-DEFINED":
			var label string
			require.NoError(t, tx.QueryRow(`SELECT e.enumlabel FROM pg_enum e JOIN pg_type ty ON ty.oid = e.enumtypid
				WHERE ty.typname = $1 ORDER BY e.enumsortorder LIMIT 1`, c.udt).Scan(&label))
			row[c.name] = label
		default:
			t.Fatalf("no plain value for %s.%s of type %s", table, c.name, c.kind)
		}
	}
	for name, value := range values {
		row[strings.ToLower(name)] = value
	}

	names := make([]string, 0, len(row))
	for name := range row {
		names = append(names, name)
	}
	sort.Strings(names)
	args := make([]any, len(names))
	for i, name := range names {
		args[i] = row[name]
	}

	_, err = tx.Exec(fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, table, strings.Join(names, ", "), placeholders(1, len(names))), args...)
	require.NoError(t, err)
}

// e2eTable is the town square of history_run_test.go with a team, an archived
// channel, a renamed twin, an old thread whose newer reply is pinned, and
// files, some of them named again as a kept post's thumbnail or preview or
// by a deleted post.
func e2eTable() *fakeHistoryTable {
	table := townTable()
	table.channel("ch-games", "team-a", "games", "P")
	table.chans = append(table.chans, historyChannel{ID: "ch-zarchived", Type: "O", Name: "old-news", DisplayName: "old-news", TeamName: "team-a", DeleteAt: 1})
	table.post(historyPost{ID: "g-old", ChannelID: "ch-games", CreateAt: daysBefore(60)})
	table.post(historyPost{ID: "arch-old", ChannelID: "ch-zarchived", CreateAt: daysBefore(90)})
	table.post(historyPost{ID: "gone", ChannelID: "ch-town", CreateAt: daysBefore(90), DeleteAt: 5})
	table.post(historyPost{ID: "keeper", ChannelID: "ch-town", CreateAt: daysBefore(1)})
	table.post(historyPost{ID: "bot-note", ChannelID: "ch-town", CreateAt: daysBefore(0)})
	table.authors = map[string]string{"bot-note": "uid-bot"}
	table.post(historyPost{ID: "t4", ChannelID: "ch-town", CreateAt: daysBefore(45)})
	table.post(historyPost{ID: "t4-r1", ChannelID: "ch-town", RootID: "t4", CreateAt: daysBefore(40)})
	table.post(historyPost{ID: "t4-pin", ChannelID: "ch-town", RootID: "t4", CreateAt: daysBefore(2), Pinned: true})
	table.file(historyFile{ID: "f-own", PostID: "p-old", Path: "2026/a/photo.jpg", Thumbnail: "2026/a/photo_thumb.jpg", Size: 100})
	table.file(historyFile{ID: "f-shared", PostID: "t3-r1", Path: "2026/c/shared.png", Size: 10})
	table.file(historyFile{ID: "f-copy", PostID: "keeper", Path: "2026/c/shared.png", Size: 10})
	table.file(historyFile{ID: "f-draft", PostID: "", Path: "2026/d/draft.png", Size: 1})
	table.file(historyFile{ID: "f-poster", PostID: "t1-r1", Path: "2026/e/poster.png", Size: 20})
	table.file(historyFile{ID: "f-poster-thumb", PostID: "keeper", Path: "2026/e/copy.png", Thumbnail: "2026/e/poster.png", Size: 20})
	table.file(historyFile{ID: "f-banner", PostID: "t1-r2", Path: "2026/f/banner.png", Size: 30})
	table.file(historyFile{ID: "f-banner-preview", PostID: "keeper", Path: "2026/f/copy.png", Preview: "2026/f/banner.png", Size: 30})
	table.file(historyFile{ID: "f-left", PostID: "t1", Path: "2026/g/left.png", Size: 40})
	table.file(historyFile{ID: "f-left-gone", PostID: "gone", Path: "2026/g/left.png", Size: 40})
	sortChannels(table)

	return table
}

func fillTemporaryTables(t *testing.T, tx *sql.Tx, table *fakeHistoryTable) {
	t.Helper()

	for _, name := range []string{"teams", "channels", "posts", "fileinfo"} {
		tempLike(t, tx, name)
	}

	insertRow(t, tx, "teams", map[string]any{"id": "team-a-id", "name": "team-a", "displayname": "Team A", "deleteat": 0})
	for _, c := range table.chans {
		team := ""
		if c.TeamName != "" {
			team = "team-a-id"
		}
		insertRow(t, tx, "channels", map[string]any{"id": c.ID, "teamid": team, "type": c.Type, "name": c.Name, "displayname": c.DisplayName, "deleteat": c.DeleteAt})
	}
	for _, p := range table.posts {
		insertRow(t, tx, "posts", map[string]any{"id": p.ID, "channelid": p.ChannelID, "rootid": p.RootID, "createat": p.CreateAt, "deleteat": p.DeleteAt, "ispinned": p.Pinned, "userid": table.author(p.ID)})
	}
	for _, f := range table.stored {
		insertRow(t, tx, "fileinfo", map[string]any{"id": f.ID, "postid": f.PostID, "path": f.Path, "thumbnailpath": f.Thumbnail, "previewpath": f.Preview, "size": f.Size, "deleteat": f.DeleteAt, "creatorid": "uid-alice"})
	}
}

func sortedPosts(posts []historyPost) []historyPost {
	sorted := append([]historyPost{}, posts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	return sorted
}

func TestHistoryE2ETheSQLReadsWhatTheRulesNeed(t *testing.T) {
	db := historyE2EDatabase(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	fake := e2eTable()
	fillTemporaryTables(t, tx, fake)
	real := sqlOver(tx)
	cutoff := daysBefore(30)

	channels, err := real.channels(ctx)
	require.NoError(t, err)
	want, _ := fake.channels(ctx)
	require.Equal(t, want, channels)

	for _, line := range [][2]string{{"team-a", "games"}, {"TEAM-A", "Town-Square"}, {"team-a", "nowhere"}} {
		got, err := real.resolveLine(ctx, line[0], line[1])
		require.NoError(t, err)
		wanted, _ := fake.resolveLine(ctx, line[0], line[1])
		require.Equal(t, wanted, got, line)
	}

	// Every page of the town square, two at a time, from each cursor.
	after := historyCursor{}
	for {
		got, err := real.oldPosts(ctx, "ch-town", cutoff, after, 2)
		require.NoError(t, err)
		wanted, _ := fake.oldPosts(ctx, "ch-town", cutoff, after, 2)
		require.Equal(t, wanted, got)
		if len(got) == 0 {
			break
		}

		gotRows, err := real.threadRows(ctx, "ch-town", cutoff, historyThreadsOf(got))
		require.NoError(t, err)
		wantedRows, _ := fake.threadRows(ctx, "ch-town", cutoff, historyThreadsOf(got))
		require.Equal(t, sortedPosts(wantedRows), sortedPosts(gotRows))

		last := got[len(got)-1]
		after = historyCursor{Channel: "ch-town", CreateAt: last.CreateAt, PostID: last.ID}
	}

	count, err := real.oldCount(ctx, "ch-zarchived", cutoff)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// The newest live post up to a time, the bot's left out.
	for _, except := range []string{"uid-bot", "uid-alice"} {
		for _, until := range []int64{historyStart.UnixMilli(), cutoff, 0} {
			got, err := real.newestPost(ctx, except, until)
			require.NoError(t, err)
			wanted, _ := fake.newestPost(ctx, except, until)
			require.Equal(t, wanted, got, "%s, %d", except, until)
		}
	}

	for _, step := range []historyStep{
		{PostID: "p-old", Thread: "p-old", Root: true},
		{PostID: "t1", Thread: "t1", Root: true},
		{PostID: "t2", Thread: "t2", Root: true},
		{PostID: "t2-r1", Thread: "t2"},
		{PostID: "t3", Thread: "t3", Root: true},
		{PostID: "t4", Thread: "t4", Root: true},
		{PostID: "t4-r1", Thread: "t4"},
		{PostID: "gone", Thread: "gone", Root: true},
		{PostID: "nobody", Thread: "nobody", Root: true},
	} {
		got, err := real.recheck(ctx, step, cutoff)
		require.NoError(t, err)
		wanted, _ := fake.recheck(ctx, step, cutoff)
		require.Equal(t, wanted, got, step.PostID)
	}

	files, err := real.files(ctx, []string{"p-old", "t3-r1", "t1", "t1-r1", "t1-r2"})
	require.NoError(t, err)
	wantedFiles, _ := fake.files(ctx, []string{"p-old", "t3-r1", "t1", "t1-r1", "t1-r2"})
	require.Equal(t, wantedFiles, files)

	checks := []struct {
		paths []string
		own   []string
	}{
		{[]string{"2026/a/photo.jpg"}, []string{"f-own"}},
		{[]string{"2026/a/photo_thumb.jpg"}, []string{"f-own"}},
		{[]string{"2026/c/shared.png"}, []string{"f-shared"}},
		{[]string{"2026/d/draft.png"}, nil},
		{[]string{"2026/z/none.png"}, nil},
		{[]string{"2026/e/poster.png"}, []string{"f-poster"}},
		{[]string{"2026/f/banner.png"}, []string{"f-banner"}},
		{[]string{"2026/g/left.png"}, []string{"f-left"}},
		// One read for every path of a root and its replies, as a run makes.
		{
			[]string{"2026/a/photo.jpg", "2026/a/photo_thumb.jpg", "2026/c/shared.png", "2026/d/draft.png", "2026/e/poster.png", "2026/f/banner.png", "2026/g/left.png", "2026/z/none.png"},
			[]string{"f-own", "f-shared", "f-poster", "f-banner", "f-left"},
		},
	}
	for _, check := range checks {
		got, err := real.pathsInUse(ctx, check.paths, check.own)
		require.NoError(t, err)
		wanted, _ := fake.pathsInUse(ctx, check.paths, check.own)
		require.Equal(t, wanted, got, check.paths)
	}
	used, _ := fake.pathsInUse(ctx, checks[len(checks)-1].paths, checks[len(checks)-1].own)
	require.Equal(t, map[string]bool{"2026/c/shared.png": true, "2026/d/draft.png": true, "2026/e/poster.png": true, "2026/f/banner.png": true}, used,
		"a kept post's file, thumbnail or preview, and an upload not posted, keep a path; a deleted post's does not")

	// A whole count, over each, with every rule and scope.
	for _, values := range []historyValues{
		{Days: 30, Scope: historyScopeAll, KeepPinnedThreads: true},
		{Days: 30, Scope: historyScopeAll, KeepPinnedThreads: false, DMs: true},
		{Days: 50, Scope: historyScopeExcept, Channels: []historyLine{{Line: "team-a/games", ID: "ch-games"}}, KeepPinnedThreads: true},
		{Days: 30, Scope: historyScopeListed, Channels: []historyLine{{Line: "team-a/games", ID: "ch-games"}}, KeepPinnedThreads: true},
	} {
		counted := func(store historyStore) historyTally {
			pass := &historyPass{
				store:  store,
				values: values,
				rules:  historyRules{Cutoff: daysBefore(values.Days), KeepPinnedThreads: values.KeepPinnedThreads},
				stop:   func() string { return "" },
			}
			tally, end := pass.run(ctx)
			require.True(t, end.Finished, end.Errors)

			return tally
		}
		require.Equal(t, counted(fake), counted(real), "%+v", values)
	}
}

// TestHistoryE2EALatePageLeavesTheEarlierOnesAlone: a page late in a channel
// takes up where the one before it ended, and doesn't pass over all that was
// read already.
func TestHistoryE2EALatePageLeavesTheEarlierOnesAlone(t *testing.T) {
	db := historyE2EDatabase(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	// Three messages a moment, and the page after the middle one of them.
	const all, at = 20000, 10000
	_, err = tx.Exec(`CREATE TEMP TABLE posts (LIKE posts INCLUDING DEFAULTS INCLUDING INDEXES) ON COMMIT DROP`)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO posts (Id, ChannelId, RootId, OriginalId, UserId, Message, CreateAt, UpdateAt, DeleteAt, IsPinned)
		SELECT 'post-' || i, 'ch-town', '', '', 'uid-alice', '', i / 3, i / 3, 0, false FROM generate_series(0, $1 - 1) i`, all)
	require.NoError(t, err)
	_, err = tx.Exec(`ANALYZE posts`)
	require.NoError(t, err)

	real := sqlOver(tx)
	after := historyCursor{CreateAt: at / 3, PostID: fmt.Sprintf("post-%d", at)}
	page, err := real.oldPosts(ctx, "ch-town", all, after, historyPageSize)
	require.NoError(t, err)
	require.Len(t, page, historyPageSize)
	require.Equal(t, fmt.Sprintf("post-%d", at+1), page[0].ID)

	var plan []string
	require.NoError(t, real.query(ctx, func(rows *sql.Rows) error {
		var line string
		defer func() { plan = append(plan, line) }()

		return rows.Scan(&line)
	}, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) `+historyOldPostsSQL, "ch-town", all, after.CreateAt, after.PostID, historyPageSize))
	passed := 0
	for _, line := range plan {
		if removed, found := strings.CutPrefix(strings.TrimSpace(line), "Rows Removed by Filter: "); found {
			count, err := strconv.Atoi(removed)
			require.NoError(t, err)
			passed += count
		}
	}
	require.LessOrEqual(t, passed, 3, "rows passed over:\n%s", strings.Join(plan, "\n"))
}

// historyFakeFromDatabase reads every row the cleanup could look at into
// memory.
func historyFakeFromDatabase(t *testing.T, ctx context.Context, tx *sql.Tx) *fakeHistoryTable {
	t.Helper()

	table := &fakeHistoryTable{}

	rows, err := tx.QueryContext(ctx, historyChannelsSQL)
	require.NoError(t, err)
	for rows.Next() {
		var c historyChannel
		require.NoError(t, rows.Scan(&c.ID, &c.Type, &c.Name, &c.DisplayName, &c.DeleteAt, &c.TeamName, &c.TeamDeleteAt))
		table.chans = append(table.chans, c)
	}
	require.NoError(t, rows.Close())

	rows, err = tx.QueryContext(ctx, `SELECT Id, ChannelId, COALESCE(RootId, ''), CreateAt, DeleteAt, IsPinned FROM Posts`)
	require.NoError(t, err)
	for rows.Next() {
		var p historyPost
		require.NoError(t, rows.Scan(&p.ID, &p.ChannelID, &p.RootID, &p.CreateAt, &p.DeleteAt, &p.Pinned))
		table.posts = append(table.posts, &p)
	}
	require.NoError(t, rows.Close())

	rows, err = tx.QueryContext(ctx, `SELECT Id, COALESCE(PostId, ''), COALESCE(Path, ''), COALESCE(ThumbnailPath, ''), COALESCE(PreviewPath, ''), COALESCE(Size, 0), DeleteAt FROM FileInfo`)
	require.NoError(t, err)
	for rows.Next() {
		f := &fakeHistoryFile{}
		require.NoError(t, rows.Scan(&f.ID, &f.PostID, &f.Path, &f.Thumbnail, &f.Preview, &f.Size, &f.DeleteAt))
		table.stored = append(table.stored, f)
	}
	require.NoError(t, rows.Close())

	return table
}

func TestHistoryE2EACountOfTheRealTablesMatchesTheRules(t *testing.T) {
	db := historyE2EDatabase(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	fake := historyFakeFromDatabase(t, ctx, tx)
	t.Logf("%d channels, %d posts, %d files", len(fake.chans), len(fake.posts), len(fake.stored))

	for _, days := range []int{7, 30, 365} {
		for _, keep := range []bool{true, false} {
			values := historyValues{Days: days, Scope: historyScopeAll, DMs: true, KeepPinnedThreads: keep, Files: historyFilesRemove}
			counted := func(store historyStore) historyTally {
				pass := &historyPass{
					store:  store,
					values: values,
					rules:  historyRules{Cutoff: historyStart.AddDate(0, 0, -days).UnixMilli(), KeepPinnedThreads: keep},
					stop:   func() string { return "" },
				}
				tally, end := pass.run(ctx)
				require.True(t, end.Finished, end.Errors)
				tally.trimChannels()

				return tally
			}

			wanted := counted(fake)
			require.Equal(t, wanted, counted(sqlOver(tx)), "days %d, whole threads %v", days, keep)
			t.Logf("days %d, whole threads %v: %d messages would go, %d kept for pins, %d under newer replies, %d archived channels skipped",
				days, keep, wanted.Messages, wanted.KeptPinned, wanted.KeptNewer, wanted.Archived)
		}
	}
}

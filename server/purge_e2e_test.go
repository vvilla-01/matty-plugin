//go:build history_e2e

package main

// Database cleanup's SQL against a real PostgreSQL with Mattermost's tables,
// which make check never runs. It needs the database's address:
//
//	MATTY_HISTORY_E2E_DSN='postgres://mmuser@localhost:5544/mattermost?sslmode=disable' \
//	  go test -tags history_e2e -count=1 -run PurgeE2E -v ./server/
//
// Mattermost's own rows are neither read nor changed: each test makes a schema
// of its own with empty tables shaped exactly like Mattermost's, sees nothing
// but that, and drops it at the end.

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// purgeE2E is a store over a schema with these tables of Mattermost's.
func purgeE2E(t *testing.T, without ...string) (*purgeSQL, *sql.DB) {
	t.Helper()

	admin := historyE2EDatabase(t)
	schema := fmt.Sprintf("matty_purge_e2e_%d", rand.Int63())
	_, err := admin.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE") })

	tables := []string{"posts", "fileinfo", "propertygroups", "channelbookmarks"}
	for _, table := range purgeByPost {
		tables = append(tables, strings.ToLower(table.Name))
	}
	for _, table := range tables {
		var there bool
		require.NoError(t, admin.QueryRow(`SELECT to_regclass('public.' || $1) IS NOT NULL`, table).Scan(&there))
		require.True(t, there, "Mattermost's %s table", table)
		if !contains(without, table) {
			_, err := admin.Exec("CREATE TABLE " + schema + "." + table + " (LIKE public." + table + " INCLUDING ALL)")
			require.NoError(t, err)
		}
	}

	connector, err := pq.NewConnector(os.Getenv("MATTY_HISTORY_E2E_DSN") + "&search_path=" + schema)
	require.NoError(t, err)
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })

	return &purgeSQL{begin: func(ctx context.Context, readOnly bool) (*sql.Tx, error) {
		return db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	}}, db
}

func contains(list []string, one string) bool {
	for _, item := range list {
		if item == one {
			return true
		}
	}

	return false
}

// putPurgeRow inserts a row, with a value of its type in every column that must
// have one and is not given.
func putPurgeRow(t *testing.T, db *sql.DB, table string, row map[string]any) {
	t.Helper()

	rows, err := db.Query(`SELECT column_name, data_type FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL`, table)
	require.NoError(t, err)
	for rows.Next() {
		var column, kind string
		require.NoError(t, rows.Scan(&column, &kind))
		if _, given := row[column]; given {
			continue
		}
		switch kind {
		case "bigint", "integer":
			row[column] = 0
		case "jsonb", "json":
			row[column] = "{}"
		case "boolean":
			row[column] = false
		default:
			row[column] = fmt.Sprintf("x%d", rand.Int63n(1e12))
		}
	}
	require.NoError(t, rows.Close())

	var columns, marks []string
	var values []any
	for column, value := range row {
		columns = append(columns, column)
		values = append(values, value)
		marks = append(marks, fmt.Sprintf("$%d", len(values)))
	}
	_, err = db.Exec("INSERT INTO "+table+" ("+strings.Join(columns, ", ")+") VALUES ("+strings.Join(marks, ", ")+")", values...)
	require.NoError(t, err, table)
}

// fill puts the table in memory into the database.
func (f *fakePurgeTable) fill(t *testing.T, db *sql.DB) {
	t.Helper()

	putPurgeRow(t, db, "propertygroups", map[string]any{"id": "flagging", "name": "content_flagging"})
	putPurgeRow(t, db, "propertygroups", map[string]any{"id": "other", "name": "another"})
	null := func(value string) any {
		if value == "" && rand.Intn(2) == 0 {
			return nil
		}

		return value
	}
	for _, post := range f.posts {
		var pinned any = post.Pinned
		if !post.Pinned && rand.Intn(4) == 0 {
			pinned = nil
		}
		putPurgeRow(t, db, "posts", map[string]any{"id": post.ID, "rootid": null(post.RootID), "originalid": null(post.OriginalID), "deleteat": post.DeleteAt, "ispinned": pinned, "createat": 1})
		if post.Flagged {
			putPurgeRow(t, db, "propertyvalues", map[string]any{"targetid": post.ID, "targettype": "post", "groupid": "flagging", "fieldid": "status"})
		}
	}
	for _, file := range f.files {
		putPurgeRow(t, db, "fileinfo", map[string]any{"id": file.ID, "postid": null(file.PostID), "path": file.Path, "thumbnailpath": null(file.Thumbnail), "previewpath": null(file.Preview), "deleteat": file.DeleteAt})
		if file.Bookmarked {
			putPurgeRow(t, db, "channelbookmarks", map[string]any{"fileinfoid": file.ID})
		} else {
			putPurgeRow(t, db, "channelbookmarks", map[string]any{"fileinfoid": file.ID, "deleteat": 5})
		}
	}
	for _, ref := range f.refs {
		table := purgeByPost[ref.Table]
		row := map[string]any{strings.ToLower(table.Column): ref.Post}
		switch table.Name {
		case "Preferences":
			row["category"], row["userid"] = "flagged_post", fmt.Sprint("u", rand.Int63n(1e12))
		case "Translations":
			row["objecttype"] = "post"
		case "PropertyValues":
			row["targettype"], row["groupid"] = "post", "other"
		}
		putPurgeRow(t, db, strings.ToLower(table.Name), row)
	}
}

// purgeLeft is everything in the database, as left says it of the table in
// memory.
func purgeLeft(t *testing.T, db *sql.DB) []string {
	t.Helper()

	left := []string{}
	add := func(query string) {
		rows, err := db.Query(query)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			left = append(left, line)
		}
	}
	add(`SELECT 'post ' || Id FROM Posts`)
	add(`SELECT 'file ' || Id FROM FileInfo`)
	for _, table := range purgeByPost {
		only := table.and()
		if table.Name == "PropertyValues" {
			only += " AND GroupId = 'other'"
		}
		add(`SELECT '` + table.Name + ` ' || ` + table.Column + ` FROM ` + table.Name + ` WHERE true` + only)
	}
	sort.Strings(left)

	return left
}

// randomPurgeTable is a server's messages, thrown together: threads, edits,
// pins, messages under review, files of every kind, each deleted long ago, just
// now or not at all, and rows about messages that are gone.
func randomPurgeTable(r *rand.Rand) *fakePurgeTable {
	f := &fakePurgeTable{}
	when := func() int64 { return []int64{0, 0, 10, 20, 20, 30, 99, 100, 200}[r.Intn(9)] }
	id := 0
	next := func(prefix string) string {
		id++
		return fmt.Sprintf("%s%03d", prefix, id)
	}
	path := func() string {
		if r.Intn(3) == 0 {
			return fmt.Sprintf("20260101/shared, %d%%.png", r.Intn(4))
		}
		return "20260101/" + next("p") + ".png"
	}
	hang := func(post string, deleteAt int64) {
		for range r.Intn(3) {
			if deleteAt == 0 && r.Intn(3) == 0 {
				deleteAt = 20
			}
			f.file(next("f"), post, path(), deleteAt)
			if r.Intn(2) == 0 {
				f.files[len(f.files)-1].Thumbnail = path()
				f.files[len(f.files)-1].Preview = path()
			}
		}
	}
	put := func(root string, deleteAt int64) string {
		post := fakePurgePost{ID: next("m"), RootID: root, DeleteAt: deleteAt, Pinned: r.Intn(8) == 0, Flagged: r.Intn(12) == 0}
		f.post(post)
		hang(post.ID, deleteAt)
		for range r.Intn(3) {
			f.posts = append(f.posts, fakePurgePost{ID: next("v"), RootID: root, OriginalID: post.ID, DeleteAt: []int64{10, 20, 99, 150}[r.Intn(4)], Pinned: r.Intn(4) == 0})
		}

		return post.ID
	}
	for range 12 {
		at := when()
		root := put("", at)
		for range r.Intn(4) {
			reply := at
			if at == 0 || r.Intn(4) == 0 {
				reply = when()
			}
			put(root, reply)
		}
	}

	// What older removals left behind.
	for range 5 {
		f.posts = append(f.posts, fakePurgePost{ID: next("v"), OriginalID: "gone", DeleteAt: when() + 1})
		put("goneroot", 20)
		f.refs = append(f.refs, fakePurgeRef{Table: r.Intn(len(purgeByPost)), Post: next("g")})
		f.file(next("f"), []string{"", "gone"}[r.Intn(2)], path(), when())
		f.files[len(f.files)-1].Bookmarked = r.Intn(3) == 0
	}

	return f
}

func TestPurgeE2ETheSQLLeavesWhatTheRulesLeave(t *testing.T) {
	for seed := range 25 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			fake := randomPurgeTable(rand.New(rand.NewSource(int64(seed))))
			store, db := purgeE2E(t)
			fake.fill(t, db)
			require.Equal(t, fake.left(), purgeLeft(t, db))
			all := len(fake.left())

			const cutoff = 100
			night := func(store purgeStore) (purgeTally, purgeEnd, []string) {
				var dropped []string
				pass := &purgePass{store: store, cutoff: cutoff, stop: func() string { return "" }, pace: func() {}}
				if seed%5 != 4 {
					pass.drop = func(path string) (int64, bool, error) {
						if strings.HasSuffix(path, "7.png") {
							return 0, false, os.ErrPermission
						}
						dropped = append(dropped, path)
						return 1, true, nil
					}
				}
				pass.run(ctx)
				require.True(t, pass.end.Finished, pass.end)
				sort.Strings(dropped)
				sort.Strings(pass.end.Errors)

				return pass.tally, pass.end, dropped
			}

			before, err := store.outlook(ctx, cutoff)
			require.NoError(t, err)
			wanted, _ := fake.outlook(ctx, cutoff)
			require.Equal(t, wanted, before)

			kept := map[string]bool{}
			for _, post := range fake.posts {
				if post.OriginalID == "" && (post.DeleteAt == 0 || post.DeleteAt >= cutoff || post.Pinned || post.Flagged) {
					kept["post "+post.ID] = true
				}
			}

			tally, end, dropped := night(store)
			wantTally, wantEnd, wantDropped := night(fake)
			left := purgeLeft(t, db)
			require.Equal(t, fake.left(), left)
			if len(end.Errors) == 0 {
				require.Equal(t, wantTally, tally)
				require.Equal(t, wantDropped, dropped)
			}
			require.Equal(t, wantEnd.Failed == 0, end.Failed == 0)
			t.Logf("%d messages, %d replies, %d versions, %d records, %d leftovers, %d failed; %d of %d rows left", tally.Messages, tally.Replies, tally.Versions, tally.Records, tally.Leftovers, end.Failed, len(left), all)
			for post := range kept {
				require.Contains(t, left, post, "live, just deleted, pinned or under review")
			}
		})
	}
}

// Tables that only some versions of Mattermost have are left out when they are
// not there.
func TestPurgeE2EWorksWithoutTheNewerTables(t *testing.T) {
	store, db := purgeE2E(t, "propertyvalues", "propertygroups", "channelbookmarks", "translations", "temporaryposts", "readreceipts")
	putPurgeRow(t, db, "posts", map[string]any{"id": "m1", "deleteat": 10})
	putPurgeRow(t, db, "posts", map[string]any{"id": "m2", "deleteat": 10, "ispinned": true})
	putPurgeRow(t, db, "posts", map[string]any{"id": "m3", "deleteat": 0})
	putPurgeRow(t, db, "reactions", map[string]any{"postid": "m1"})
	putPurgeRow(t, db, "fileinfo", map[string]any{"id": "f1", "deleteat": 10, "path": "x"})

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func() {}, drop: func(string) (int64, bool, error) { return 5, true, nil }}
	pass.run(context.Background())
	require.Equal(t, purgeEnd{Finished: true}, pass.end)
	require.Equal(t, purgeTally{Messages: 1, Records: 1, Files: 1, Bytes: 5}, pass.tally)

	ids := []string{}
	rows, err := db.Query(`SELECT Id FROM Posts ORDER BY Id`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.Equal(t, []string{"m2", "m3"}, ids)
}

// A message that cannot be removed, here for another table that points at it,
// stays whole, and holds up no other.
func TestPurgeE2EAMessageGoesWholeOrNotAtAll(t *testing.T) {
	store, db := purgeE2E(t)
	fake := &fakePurgeTable{}
	for i := range 6 {
		fake.post(fakePurgePost{ID: fmt.Sprint("m", i), DeleteAt: 10})
		fake.posts = append(fake.posts, fakePurgePost{ID: fmt.Sprint("v", i), OriginalID: fmt.Sprint("m", i), DeleteAt: 5})
	}
	fake.fill(t, db)
	_, err := db.Exec(`CREATE TABLE somebodyelses (post varchar(26) REFERENCES posts (id))`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO somebodyelses VALUES ('m3')`)
	require.NoError(t, err)

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func() {}}
	pass.run(context.Background())
	require.True(t, pass.end.Finished)
	require.Equal(t, 1, pass.end.Failed)
	require.Contains(t, pass.end.Errors[0], "somebodyelses")
	require.Equal(t, 5, pass.tally.Messages)
	require.Equal(t, 5, pass.tally.Versions)

	want := []string{"post m3", "post v3"}
	for _, table := range purgeByPost {
		want = append(want, table.Name+" m3")
	}
	sort.Strings(want)
	require.Equal(t, want, purgeLeft(t, db))
}

// A message brought back, or pinned, between the page and its batch stays.
func TestPurgeE2EEachBatchLooksAgain(t *testing.T) {
	ctx := context.Background()
	store, db := purgeE2E(t)
	for i := range 5 {
		putPurgeRow(t, db, "posts", map[string]any{"id": fmt.Sprint("m", i), "deleteat": 10})
	}
	page, err := store.page(ctx, purgeRoots, 100, purgeRow{}, 200)
	require.NoError(t, err)
	require.Len(t, page, 5)

	_, err = db.Exec(`UPDATE Posts SET DeleteAt = 0 WHERE Id = 'm1'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE Posts SET IsPinned = true WHERE Id = 'm2'`)
	require.NoError(t, err)
	putPurgeRow(t, db, "posts", map[string]any{"id": "r3", "rootid": "m3", "deleteat": 0})

	batch, err := store.remove(ctx, purgeRoots, 100, []string{"m0", "m1", "m2", "m3", "m4"}, nil)
	require.NoError(t, err)
	require.Equal(t, 2, batch.Messages)
	require.Equal(t, []string{"post m1", "post m2", "post m3", "post r3"}, purgeLeft(t, db))
}

// A row somebody else holds does not hold up the night: it is given up on, and
// the others go.
func TestPurgeE2EALockedMessageIsLeftForAnotherNight(t *testing.T) {
	store, db := purgeE2E(t)
	for i := range 3 {
		putPurgeRow(t, db, "posts", map[string]any{"id": fmt.Sprint("m", i), "deleteat": 10})
	}
	other, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = other.Rollback() }()
	_, err = other.Exec(`SELECT 1 FROM Posts WHERE Id = 'm1' FOR UPDATE`)
	require.NoError(t, err)

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func() {}}
	pass.run(context.Background())
	require.Equal(t, 1, pass.end.Failed)
	require.Equal(t, 2, pass.tally.Messages)
	require.Equal(t, []string{"post m1"}, purgeLeft(t, db))
}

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
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// purgeE2E is a store over a schema with these tables of Mattermost's.
func purgeE2E(t *testing.T, without ...string) (*purgeSQL, *sql.DB) {
	t.Helper()

	tables := []string{}
	for _, table := range []string{"posts", "fileinfo", "propertygroups", "channelbookmarks"} {
		if !contains(without, table) {
			tables = append(tables, table)
		}
	}
	for _, table := range purgeByPost {
		if name := strings.ToLower(table.Name); !contains(without, name) {
			tables = append(tables, name)
		}
	}
	db := e2eSchema(t, tables...)

	return &purgeSQL{db: &lentDB{db: db}}, db
}

// e2eSchema is a schema of a test's own with empty tables shaped exactly like
// these of Mattermost's, and nothing else to be seen.
func e2eSchema(t *testing.T, tables ...string) *sql.DB {
	t.Helper()

	admin := historyE2EDatabase(t)
	schema := fmt.Sprintf("matty_purge_e2e_%d", rand.Int63())
	_, err := admin.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE") })
	for _, table := range tables {
		_, err := admin.Exec("CREATE TABLE " + schema + "." + table + " (LIKE public." + table + " INCLUDING ALL)")
		require.NoError(t, err, "Mattermost's %s table", table)
	}

	connector, err := pq.NewConnector(os.Getenv("MATTY_HISTORY_E2E_DSN") + "&search_path=" + schema + "&application_name=" + schema)
	require.NoError(t, err)
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })

	return db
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
			return fmt.Sprintf("20260101/shared, 'it's\\' %d%%.png", r.Intn(4))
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
				pass := &purgePass{store: store, cutoff: cutoff, stop: func() string { return "" }, pace: func(time.Duration) {}}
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
			require.Equal(t, wantTally, tally)
			require.Equal(t, wantDropped, dropped)
			require.Equal(t, wantEnd, end)
			t.Logf("%d messages, %d replies, %d versions, %d records, %d leftovers, %d failed; %d of %d rows left", tally.Messages, tally.Replies, tally.Versions, tally.Records, tally.Leftovers, end.Failed, len(left), all)
			for post := range kept {
				require.Contains(t, left, post, "live, just deleted, pinned or under review")
			}
		})
	}
}

// The records of a message's files stay when it goes, marked deleted, so that the
// same night takes the files, or any later one, whatever days are set by then.
func TestPurgeE2EAMessageLeavesItsFileRecordsMarked(t *testing.T) {
	store, db := purgeE2E(t)
	for id, at := range map[string]int{"m1": 10, "m2": 0} {
		putPurgeRow(t, db, "posts", map[string]any{"id": id, "deleteat": at})
	}
	for id, post := range map[string]string{"f1": "m1", "f2": "m2"} {
		putPurgeRow(t, db, "fileinfo", map[string]any{"id": id, "postid": post, "deleteat": 0, "path": id})
	}
	putPurgeRow(t, db, "fileinfo", map[string]any{"id": "f3", "postid": "m1", "deleteat": 9, "path": "f3"})

	putPurgeRow(t, db, "fileinfo", map[string]any{"id": "f4", "postid": "m1", "deleteat": 200, "path": "f4"})

	batch, err := store.remove(context.Background(), purgeRoots, 100, []string{"m1", "m2"})
	require.NoError(t, err)
	require.Equal(t, purgeBatch{Messages: 1}, batch)

	for id, want := range map[string]int64{"f1": 1, "f2": 0, "f3": 1, "f4": 1} {
		var at int64
		require.NoError(t, db.QueryRow(`SELECT DeleteAt FROM FileInfo WHERE Id = $1`, id).Scan(&at))
		require.Equal(t, want, at, id)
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

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func(time.Duration) {}, drop: func(string) (int64, bool, error) { return 5, true, nil }}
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
// stays whole, with its file, and holds up no other.
func TestPurgeE2EAMessageGoesWholeOrNotAtAll(t *testing.T) {
	store, db := purgeE2E(t)
	fake := &fakePurgeTable{}
	for i := range 6 {
		fake.post(fakePurgePost{ID: fmt.Sprint("m", i), DeleteAt: 10})
		fake.posts = append(fake.posts, fakePurgePost{ID: fmt.Sprint("v", i), OriginalID: fmt.Sprint("m", i), DeleteAt: 5})
		fake.file(fmt.Sprint("f", i), fmt.Sprint("m", i), fmt.Sprint("path", i), 10)
	}
	fake.fill(t, db)
	_, err := db.Exec(`CREATE TABLE somebodyelses (post varchar(26) REFERENCES posts (id))`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO somebodyelses VALUES ('m3')`)
	require.NoError(t, err)

	var dropped []string
	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func(time.Duration) {}, drop: func(path string) (int64, bool, error) {
		dropped = append(dropped, path)
		return 1, true, nil
	}}
	pass.run(context.Background())
	require.True(t, pass.end.Finished)
	require.Equal(t, 1, pass.end.Failed)
	require.Contains(t, pass.end.Errors[0], "somebodyelses")
	require.Equal(t, purgeTally{Messages: 5, Versions: 5, Records: 5, Files: 5, Bytes: 5}, pass.tally)
	require.ElementsMatch(t, []string{"path0", "path1", "path2", "path4", "path5"}, dropped)

	want := []string{"post m3", "post v3", "file f3"}
	for _, table := range purgeByPost {
		want = append(want, table.Name+" m3")
	}
	sort.Strings(want)
	require.Equal(t, want, purgeLeft(t, db))
}

// purgeSlow makes the removal of a thread's record take a while, with everything
// that the step has locked by then held for as long.
func purgeSlow(t *testing.T, db *sql.DB, seconds string) {
	t.Helper()

	_, err := db.Exec(`CREATE FUNCTION slow() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(` + seconds + `); RETURN OLD; END $$`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TRIGGER slow BEFORE DELETE ON Threads FOR EACH ROW EXECUTE FUNCTION slow()`)
	require.NoError(t, err)
}

// purgeAtWork waits until a step of this test's store is there.
func purgeAtWork(t *testing.T, db *sql.DB) {
	t.Helper()

	require.Eventually(t, func() bool {
		var there bool
		require.NoError(t, db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
WHERE wait_event = 'PgSleep' AND query LIKE '/* matty %' AND starts_with(application_name, current_schema()))`).Scan(&there))
		return there
	}, 20*time.Second, 20*time.Millisecond)
}

// The plugin's end breaks off the step the database is at, however long that
// would still have taken, and what comes of it is nothing at all. The
// connections it used are Mattermost's: nothing is left open or unread on them.
func TestPurgeE2EAStepThatIsBrokenOffLeavesNothingBehind(t *testing.T) {
	store, db := purgeE2E(t)
	(&fakePurgeTable{}).post(fakePurgePost{ID: "m0", DeleteAt: 10}).post(fakePurgePost{ID: "m1", DeleteAt: 10}).file("f0", "m0", "path0", 10).fill(t, db)
	left := purgeLeft(t, db)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := store.remove(ctx, purgeRoots, 100, []string{"m0", "m1"})
	require.ErrorIs(t, err, context.Canceled)

	connector, err := pq.NewConnector(os.Getenv("MATTY_HISTORY_E2E_DSN") + "&application_name=" + purgeSchema(t, db) + "_lent&search_path=" + purgeSchema(t, db))
	require.NoError(t, err)
	lent := sql.OpenDB(connector)
	defer lent.Close()
	store = &purgeSQL{db: &lentDB{db: lent}}
	require.NoError(t, store.tables(context.Background()))

	purgeSlow(t, db, "30")
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	var stopped time.Time
	go func() {
		purgeAtWork(t, db)
		stopped = time.Now()
		cancel()
	}()
	batch, err := store.remove(ctx, purgeRoots, 100, []string{"m0", "m1"})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, purgeBatch{}, batch)
	require.Less(t, time.Since(stopped), time.Second)
	require.Equal(t, left, purgeLeft(t, db))

	// Every connection there is does its next owner's work.
	var states string
	require.NoError(t, db.QueryRow(`SELECT string_agg(DISTINCT state, ', ') FROM pg_stat_activity WHERE application_name = current_schema() || '_lent'`).Scan(&states))
	require.Equal(t, "idle", states)
	var conns []*sql.Conn
	for range lent.Stats().Idle {
		conn, err := lent.Conn(context.Background())
		require.NoError(t, err)
		conns = append(conns, conn)
	}
	require.NotEmpty(t, conns)
	for _, conn := range conns {
		var limits string
		require.NoError(t, conn.QueryRowContext(context.Background(), `SELECT $1 || current_setting('statement_timeout') || current_setting('lock_timeout') || current_setting('transaction_read_only')`, "x").Scan(&limits))
		require.Equal(t, "x00off", limits)
		require.NoError(t, conn.Close())
	}
}

func purgeSchema(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	require.NoError(t, db.QueryRow(`SELECT current_schema()`).Scan(&schema))

	return schema
}

// What only reads can change nothing, and one step never waits for long.
func TestPurgeE2EEveryStepHasItsLimits(t *testing.T) {
	ctx := context.Background()
	store, db := purgeE2E(t)
	putPurgeRow(t, db, "posts", map[string]any{"id": "m0", "deleteat": 10})
	err := store.read(ctx, `DELETE FROM Posts RETURNING 1`, func(*sql.Rows) error { return nil })
	require.ErrorContains(t, err, "read-only")
	const limits = `current_setting('statement_timeout') || ' ' || current_setting('lock_timeout')`
	var got string
	require.NoError(t, store.read(ctx, `SELECT `+limits, func(rows *sql.Rows) error { return rows.Scan(&got) }))
	require.Equal(t, "5min 5s", got)
	changed, err := store.change(ctx, `SELECT 1 FROM generate_series(1, 7) WHERE `+limits+` = '1min 400ms'`)
	require.NoError(t, err)
	require.Equal(t, 7, changed)
	db.SetMaxOpenConns(1)
	require.NoError(t, db.QueryRow(`SELECT `+limits).Scan(&got))
	require.Equal(t, "0 0", got, "they end with the step")
	require.Equal(t, []string{"post m0"}, purgeLeft(t, db))
}

// Ids are the database's own, and still never more than ids in a statement.
func TestPurgeE2EAnIDIsOnlyAnID(t *testing.T) {
	ctx := context.Background()
	store, db := purgeE2E(t)
	odd := []string{`') OR ('' = '`, `\') OR true --`, `a'b\c`}
	for _, id := range append([]string{"m0"}, odd...) {
		putPurgeRow(t, db, "posts", map[string]any{"id": id, "deleteat": 10})
	}
	page, err := store.page(ctx, purgeRoots, 100, purgeRow{DeleteAt: 10, ID: odd[0]}, 200)
	require.NoError(t, err)
	require.Len(t, page, 3)
	batch, err := store.remove(ctx, purgeRoots, 100, odd[:2])
	require.NoError(t, err)
	require.Equal(t, 2, batch.Messages)
	require.Equal(t, []string{"post " + odd[2], "post m0"}, purgeLeft(t, db))
	batch, err = store.remove(ctx, purgeRoots, 100, odd[2:])
	require.NoError(t, err)
	require.Equal(t, 1, batch.Messages)
}

// A file that two records name goes once, however many files there are; one that
// a record still names, be it as a thumbnail, stays.
func TestPurgeE2EASharedFileGoesWithTheLast(t *testing.T) {
	store, db := purgeE2E(t)
	_, err := db.Exec(`INSERT INTO fileinfo (id, creatorid, postid, createat, updateat, deleteat, path, thumbnailpath, previewpath, name, extension, size, mimetype)
SELECT 'f' || lpad(n::text, 4, '0'), '', 'gone', 1, 1, 10, CASE WHEN n IN (0, 199, 1199) THEN 'shared' ELSE 'path' || n END, '', '', '', '', 1, '' FROM generate_series(0, 1199) n`)
	require.NoError(t, err)
	putPurgeRow(t, db, "posts", map[string]any{"id": "live", "deleteat": 0})
	putPurgeRow(t, db, "fileinfo", map[string]any{"id": "flive", "postid": "live", "deleteat": 0, "path": "own", "thumbnailpath": "path5", "previewpath": "path6"})

	dropped := map[string]int{}
	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func(time.Duration) {}, drop: func(path string) (int64, bool, error) {
		dropped[path]++
		return 1, true, nil
	}}
	pass.run(context.Background())
	require.Equal(t, purgeEnd{Finished: true}, pass.end)
	require.Equal(t, purgeTally{Records: 1200, Files: 1196, Bytes: 1196}, pass.tally)
	require.Len(t, dropped, 1196)
	require.Equal(t, 1, dropped["shared"])
	require.Zero(t, dropped["path5"]+dropped["path6"]+dropped["own"])
	require.Equal(t, []string{"file flive", "post live"}, purgeLeft(t, db))
}

// A message brought back, pinned or deleted anew between the page and its batch
// stays.
func TestPurgeE2EEachBatchLooksAgain(t *testing.T) {
	ctx := context.Background()
	store, db := purgeE2E(t)
	for i := range 6 {
		putPurgeRow(t, db, "posts", map[string]any{"id": fmt.Sprint("m", i), "deleteat": 10})
	}
	page, err := store.page(ctx, purgeRoots, 100, purgeRow{}, 200)
	require.NoError(t, err)
	require.Len(t, page, 6)

	_, err = db.Exec(`UPDATE Posts SET DeleteAt = 0 WHERE Id = 'm1'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE Posts SET IsPinned = true WHERE Id = 'm2'`)
	require.NoError(t, err)
	putPurgeRow(t, db, "posts", map[string]any{"id": "r3", "rootid": "m3", "deleteat": 0})
	_, err = db.Exec(`UPDATE Posts SET DeleteAt = 100 WHERE Id = 'm5'`)
	require.NoError(t, err)

	batch, err := store.remove(ctx, purgeRoots, 100, []string{"m0", "m1", "m2", "m3", "m4", "m5"})
	require.NoError(t, err)
	require.Equal(t, 2, batch.Messages)
	require.Equal(t, []string{"post m1", "post m2", "post m3", "post m5", "post r3"}, purgeLeft(t, db))
}

// The words that delete hold the rules by themselves: whatever a batch is
// given, it takes nothing back that may not go, but gives up.
func TestPurgeE2ETheLastWordsHoldTheRulesToo(t *testing.T) {
	ctx := context.Background()
	store, db := purgeE2E(t)
	require.NoError(t, store.tables(ctx))
	putPurgeRow(t, db, "posts", map[string]any{"id": "live", "deleteat": 0})
	putPurgeRow(t, db, "posts", map[string]any{"id": "pinned", "deleteat": 10, "ispinned": true})
	putPurgeRow(t, db, "posts", map[string]any{"id": "young", "deleteat": 100})
	putPurgeRow(t, db, "posts", map[string]any{"id": "version", "deleteat": 10, "originalid": "live"})
	putPurgeRow(t, db, "posts", map[string]any{"id": "due", "deleteat": 10})
	left := purgeLeft(t, db)
	for _, c := range []struct {
		kind purgeKind
		id   string
	}{{purgeRoots, "live"}, {purgeRoots, "pinned"}, {purgeReplies, "pinned"}, {purgeRoots, "young"}, {purgeRoots, "version"}, {purgeVersions, "live"}, {purgeVersions, "due"}} {
		_, err := store.removeAs(ctx, c.kind, 100, []string{"due", c.id}, "true")
		require.ErrorIs(t, err, errPurgeChanged, c.id)
		require.Equal(t, left, purgeLeft(t, db), c.id)
	}
}

// Nobody can pin a message or bring it back while its batch is at work.
func TestPurgeE2EABatchHoldsItsMessages(t *testing.T) {
	store, db := purgeE2E(t)
	fake := (&fakePurgeTable{}).post(fakePurgePost{ID: "m0", DeleteAt: 10})
	fake.fill(t, db)

	// The batch is at this long after it has looked at its messages, and has
	// not deleted them yet.
	purgeSlow(t, db, "3")
	done := make(chan error, 1)
	go func() {
		batch, err := store.remove(context.Background(), purgeRoots, 100, []string{"m0"})
		if err == nil && batch.Messages != 1 {
			err = fmt.Errorf("removed %+v", batch)
		}
		done <- err
	}()
	purgeAtWork(t, db)

	other, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = other.Rollback() }()
	_, err = other.Exec(`SET LOCAL lock_timeout = '300ms'`)
	require.NoError(t, err)
	_, err = other.Exec(`UPDATE Posts SET IsPinned = true, DeleteAt = 0 WHERE Id = 'm0'`)
	require.ErrorContains(t, err, "lock timeout")
	require.NoError(t, other.Rollback())

	require.NoError(t, <-done)
	require.Empty(t, purgeLeft(t, db))
}

// A row somebody else is changing is left for another night, at once, and the
// others go.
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

	batch, err := store.remove(context.Background(), purgeRoots, 100, []string{"m0", "m1", "m2"})
	require.NoError(t, err)
	require.Equal(t, purgeBatch{Messages: 2}, batch)
	require.Equal(t, []string{"post m1"}, purgeLeft(t, db))
}

// A message with a row that somebody else is changing is left for another night
// as well, as no failure, and the others go. The step gives up before PostgreSQL
// looks for two that wait for each other: it may fail the other one.
func TestPurgeE2EARowThatSomebodyIsAtWorkOnHoldsUpNothing(t *testing.T) {
	store, db := purgeE2E(t)
	fake := (&fakePurgeTable{}).post(fakePurgePost{ID: "m0", DeleteAt: 10}).post(fakePurgePost{ID: "m1", DeleteAt: 10}).post(fakePurgePost{ID: "m2", DeleteAt: 10})
	fake.fill(t, db)
	other, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = other.Rollback() }()
	_, err = other.Exec(`UPDATE ThreadMemberships SET UnreadMentions = 0 WHERE PostId = 'm1'`)
	require.NoError(t, err)

	_, err = store.remove(context.Background(), purgeRoots, 100, []string{"m1"})
	require.Error(t, err)
	require.True(t, purgeBusy(err), err)

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func(time.Duration) {}}
	pass.run(context.Background())
	require.Equal(t, purgeEnd{Finished: true}, pass.end)
	require.Equal(t, 2, pass.tally.Messages)
	require.Contains(t, purgeLeft(t, db), "post m1")

	require.NoError(t, other.Commit())
	pass.run(context.Background())
	require.Empty(t, purgeLeft(t, db))

	var deadlock string
	require.NoError(t, db.QueryRow(`SELECT boot_val FROM pg_settings WHERE name = 'deadlock_timeout'`).Scan(&deadlock))
	require.Equal(t, "1000", deadlock)
	require.Contains(t, purgeLimits, "lock_timeout = '400ms'")
}

// What says which files are still to go is held to the rules as well.
func TestPurgeE2EOnlyRecordsThatMayGoAreForgotten(t *testing.T) {
	store, db := purgeE2E(t)
	putPurgeRow(t, db, "posts", map[string]any{"id": "live", "deleteat": 0})
	for id, row := range map[string]map[string]any{
		"live": {"postid": "live", "deleteat": 10}, "standing": {"postid": "gone", "deleteat": 0}, "young": {"postid": "", "deleteat": 100}, "due": {"postid": "gone", "deleteat": 10},
	} {
		row["id"], row["path"] = id, id
		putPurgeRow(t, db, "fileinfo", row)
	}
	ids := []string{"live", "standing", "young", "due"}
	files, err := store.filesOf(context.Background(), 100, ids)
	require.NoError(t, err)
	require.Equal(t, []historyFile{{ID: "due", Path: "due"}}, files)
	gone, err := store.forget(context.Background(), 100, ids)
	require.NoError(t, err)
	require.Equal(t, 1, gone)
	require.Equal(t, []string{"file live", "file standing", "file young", "post live"}, purgeLeft(t, db))
}

// A page of versions has only those that may go, however many edits there are of
// messages that stand.
func TestPurgeE2EVersionsOfStandingMessagesArePassedBy(t *testing.T) {
	store, db := purgeE2E(t)
	putPurgeRow(t, db, "posts", map[string]any{"id": "live", "deleteat": 0})
	for i := range 5 {
		putPurgeRow(t, db, "posts", map[string]any{"id": fmt.Sprint("a", i), "originalid": "live", "deleteat": 10})
		putPurgeRow(t, db, "posts", map[string]any{"id": fmt.Sprint("b", i), "originalid": "gone", "deleteat": 10})
	}
	page, err := store.page(context.Background(), purgeVersions, 100, purgeRow{}, 3)
	require.NoError(t, err)
	require.Equal(t, []purgeRow{{10, "b0"}, {10, "b1"}, {10, "b2"}}, page)
	page, err = store.page(context.Background(), purgeVersions, 100, page[2], 3)
	require.NoError(t, err)
	require.Equal(t, []purgeRow{{10, "b3"}, {10, "b4"}}, page)

	batch, err := store.remove(context.Background(), purgeVersions, 100, []string{"a0", "a1", "b0"})
	require.NoError(t, err)
	require.Equal(t, purgeBatch{Versions: 1}, batch)
}

// The search for leftovers takes rows about messages that are gone, and none of
// anything else, least of all people's settings, which share a table with what
// they saved.
func TestPurgeE2EWhatIsNoLeftoverStays(t *testing.T) {
	store, db := purgeE2E(t)
	putPurgeRow(t, db, "posts", map[string]any{"id": "live", "deleteat": 0})
	putPurgeRow(t, db, "posts", map[string]any{"id": "due", "deleteat": 10})
	for i, row := range []struct {
		table string
		stays bool
		row   map[string]any
	}{
		{"preferences", true, map[string]any{"category": "theme", "name": ""}},
		{"preferences", true, map[string]any{"category": "display_settings", "name": "gone"}},
		{"preferences", true, map[string]any{"category": "tutorial_step", "name": "due"}},
		{"preferences", true, map[string]any{"category": "flagged_post", "name": "live"}},
		{"preferences", false, map[string]any{"category": "flagged_post", "name": "gone"}},
		{"preferences", false, map[string]any{"category": "flagged_post", "name": "due"}},
		{"translations", true, map[string]any{"objecttype": "channel", "objectid": "gone"}},
		{"translations", true, map[string]any{"objecttype": "channel", "objectid": "due"}},
		{"translations", false, map[string]any{"objecttype": "post", "objectid": "gone"}},
		{"propertyvalues", true, map[string]any{"targettype": "user", "targetid": "gone"}},
		{"propertyvalues", true, map[string]any{"targettype": "user", "targetid": "due"}},
		{"propertyvalues", true, map[string]any{"targettype": "post", "targetid": "gone"}},
		{"propertyvalues", false, map[string]any{"targettype": "post", "targetid": "due"}},
		{"temporaryposts", true, map[string]any{"postid": "gone"}},
		{"temporaryposts", false, map[string]any{"postid": "due"}},
		{"readreceipts", true, map[string]any{"postid": "gone"}},
		{"readreceipts", false, map[string]any{"postid": "due"}},
		{"reactions", true, map[string]any{"postid": "live"}},
		{"reactions", false, map[string]any{"postid": "gone"}},
		{"threads", true, map[string]any{"postid": "live"}},
		{"threads", false, map[string]any{"postid": "gone"}},
	} {
		putPurgeRow(t, db, row.table, row.row)
		var where []string
		for column, value := range row.row {
			if text, is := value.(string); is && !strings.HasPrefix(text, "x") {
				where = append(where, column+" = '"+text+"'")
			}
		}
		count := "SELECT COUNT(*) FROM " + row.table + " WHERE " + strings.Join(where, " AND ")
		t.Cleanup(func() {
			left := 0
			require.NoError(t, db.QueryRow(count).Scan(&left))
			require.Equal(t, row.stays, left == 1, "%d: %s", i, count)
		})
	}

	pass := &purgePass{store: store, cutoff: 100, stop: func() string { return "" }, pace: func(time.Duration) {}}
	pass.run(context.Background())
	require.Equal(t, purgeEnd{Finished: true}, pass.end)
}

func countOf(t *testing.T, db *sql.DB, what string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM "+what).Scan(&n))

	return n
}

// The chat of a stream goes whole, with everything that hangs on it, and
// nothing of any other channel does: not of one that differs from it in a
// single thing that is known of it, either.
func TestPurgeE2EStreamChat(t *testing.T) {
	tables := []string{"posts", "channels", "propertygroups", "fileinfo"}
	for _, table := range slices.Concat(purgeByPost, chatByChannel) {
		if name := strings.ToLower(table.Name); !contains(tables, name) {
			tables = append(tables, name)
		}
	}
	db := e2eSchema(t, tables...)
	store := &purgeSQL{db: &lentDB{db: db}}

	id := func(letter string) string { return strings.Repeat(letter, 26) }
	room := chatRoom{ChannelID: id("c"), Name: chatNamePrefix + id("n"), CreatorID: id("b")}
	fill := func(channel string, change map[string]any) {
		row := map[string]any{"id": channel, "name": room.Name + channel, "type": "P", "creatorid": room.CreatorID, "deleteat": 5}
		for column, value := range change {
			row[column] = value
		}
		putPurgeRow(t, db, "channels", row)
		for i := range chatPostsAtOnce + 3 {
			post := fmt.Sprintf("%s%03d", channel[:20], i)
			putPurgeRow(t, db, "posts", map[string]any{"id": post, "channelid": channel, "deleteat": i % 2})
			if i < 3 {
				putPurgeRow(t, db, "fileinfo", map[string]any{"id": post, "postid": post, "deleteat": 0})
				for _, table := range purgeByPost {
					row := map[string]any{strings.ToLower(table.Column): post}
					if only := strings.Split(table.Only, " = "); len(only) == 2 {
						row[strings.ToLower(only[0])] = strings.Trim(only[1], "'")
					}
					putPurgeRow(t, db, strings.ToLower(table.Name), row)
				}
			}
		}
		// Sent up and never posted, and posted elsewhere.
		putPurgeRow(t, db, "fileinfo", map[string]any{"id": channel[:25] + "1", "channelid": channel, "postid": "", "deleteat": 0})
		putPurgeRow(t, db, "fileinfo", map[string]any{"id": channel[:25] + "2", "channelid": channel, "postid": "elsewhere", "deleteat": 0})
		for _, table := range chatByChannel {
			row := map[string]any{strings.ToLower(table.Column): channel}
			if only := strings.Split(table.Only, " = "); len(only) == 2 {
				row[strings.ToLower(only[0])] = strings.Trim(only[1], "'")
			}
			putPurgeRow(t, db, strings.ToLower(table.Name), row)
		}
	}
	count := func() map[string]int {
		counts := map[string]int{}
		for _, table := range tables {
			counts[table] = countOf(t, db, table)
		}

		return counts
	}

	fill(id("d"), nil)
	rest := count()

	// Not the one that was made: nothing of it goes.
	fill(room.ChannelID, map[string]any{"name": room.Name})
	all := count()
	for name, change := range map[string]string{
		"another name":    "name = 'town-square'",
		"a message":       "type = 'D'",
		"somebody else's": "creatorid = 'x'",
		"not archived":    "deleteat = 0",
	} {
		_, err := db.Exec("UPDATE channels SET " + change + " WHERE id = '" + room.ChannelID + "'")
		require.NoError(t, err)
		require.ErrorIs(t, store.removeChat(t.Context(), room), errChatLeft, name)
		require.Equal(t, all, count(), name)
		_, err = db.Exec("UPDATE channels SET name = $2, type = 'P', creatorid = $3, deleteat = 5 WHERE id = $1", room.ChannelID, room.Name, room.CreatorID)
		require.NoError(t, err)
	}

	// Made public by an admin it still is the one that was made.
	_, err := db.Exec("UPDATE channels SET type = 'O' WHERE id = $1", room.ChannelID)
	require.NoError(t, err)
	require.NoError(t, store.removeChat(t.Context(), room))

	// The records of its files stay, marked for Database cleanup, which takes the
	// files. Those of the other are as they were.
	gone, err := db.Exec("DELETE FROM fileinfo WHERE deleteat = 1 AND id LIKE 'c%'")
	require.NoError(t, err)
	n, err := gone.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 4, n)
	_, err = db.Exec("DELETE FROM fileinfo WHERE id = $1", room.ChannelID[:25]+"2")
	require.NoError(t, err)
	require.Zero(t, countOf(t, db, "fileinfo WHERE deleteat <> 0"))
	require.Equal(t, rest, count(), "all of it, and nothing of the other")
	require.NoError(t, store.removeChat(t.Context(), room), "once more, as after a restart in between")
	require.Equal(t, rest, count())
}

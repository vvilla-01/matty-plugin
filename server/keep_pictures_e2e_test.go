//go:build history_e2e

package main

// What still shows a kept picture, read from a real PostgreSQL with Mattermost's
// tables, which make check never does. It needs the database's address:
//
//	MATTY_HISTORY_E2E_DSN='postgres://mmuser@localhost:5544/mattermost?sslmode=disable' \
//	  go test -tags history_e2e -count=1 -run ShownE2E -v ./server/
//
// Mattermost's own rows are neither read nor changed (e2eSchema).

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func shownE2E(t *testing.T) (*shownSQL, *sql.DB) {
	t.Helper()
	db := e2eSchema(t, "posts", "linkmetadata", "channels", "channelbookmarks", "drafts", "scheduledposts", "temporaryposts", "users", "bots")

	return &shownSQL{db: &lentDB{db: db}, pause: func(context.Context, time.Duration) {}}, db
}

func TestShownE2EMessages(t *testing.T) {
	s, db := shownE2E(t)
	put := func(id string, row map[string]any) {
		row["id"] = id
		putPurgeRow(t, db, "posts", row)
	}
	put("standing", map[string]any{"message": "https://a.example/standing", "deleteat": 0, "updateat": 5000})
	put("null", map[string]any{"message": "www.a.example/null"})
	put("card", map[string]any{"message": "", "props": `{"attachments": [{"image_url": "https://a.example/card?a=1&b=2"}]}`, "deleteat": 0, "updateat": 5001})
	put("deleted", map[string]any{"message": "https://a.example/deleted", "deleteat": 5, "updateat": 5002})
	put("version", map[string]any{"message": "https://a.example/version", "deleteat": 5, "originalid": "standing"})
	put("version2", map[string]any{"message": "https://a.example/version2", "deleteat": 5, "originalid": "deleted"})
	put("version3", map[string]any{"message": "https://a.example/version3", "deleteat": 5, "originalid": "gone"})
	put("nothing", map[string]any{"message": "no link: a.example/x", "deleteat": 0})
	put("proxied", map[string]any{"message": "![](/api/v4/image?url=https%3a%2f%2Fa.example%2Fproxied)", "deleteat": 0})
	put("twice", map[string]any{"message": "![](/x?u=https%253A%252F%252Fa.example%252Ftwice)", "deleteat": 0})
	put("zlast", map[string]any{"message": "nor here", "deleteat": 0})

	got := []string{}
	require.NoError(t, s.messages(context.Background(), func(text string) {
		if text != "" && text != "{}" {
			got = append(got, text)
		}
	}))
	require.ElementsMatch(t, []string{
		"https://a.example/standing", "www.a.example/null", "https://a.example/version",
		`{"attachments": [{"image_url": "https://a.example/card?a=1&b=2"}]}`,
		"![](/api/v4/image?url=https%3a%2f%2Fa.example%2Fproxied)", "![](/x?u=https%253A%252F%252Fa.example%252Ftwice)",
	}, got)

	since := []string{}
	require.NoError(t, s.written(context.Background(), time.UnixMilli(5000), func(text string) {
		if text != "" && text != "{}" {
			since = append(since, text)
		}
	}))
	require.ElementsMatch(t, []string{"https://a.example/standing", `{"attachments": [{"image_url": "https://a.example/card?a=1&b=2"}]}`}, since)
}

// Every message is come to once, however many there are and whatever their ids.
func TestShownE2EPages(t *testing.T) {
	s, db := shownE2E(t)
	const many = 3*shownPage + 17
	_, err := db.Exec(`INSERT INTO posts (id, message, deleteat) SELECT substr(md5(i::text), 1, 26), CASE WHEN i % 7 = 0 THEN 'https://a.example/' || i ELSE 'words' END, 0 FROM generate_series(1, $1::int) i`, many)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO linkmetadata (hash, url, "timestamp", type, data) SELECT (i - 3000)::bigint * 1000003, 'https://a.example/' || i, 0, CASE WHEN i % 2 = 0 THEN 'opengraph' ELSE 'image' END, '{"images": [{"url": "https://a.example/p"}]}' FROM generate_series(1, $1::int) i`, many)
	require.NoError(t, err)

	found, pages := map[string]int{}, map[string]int{}
	require.NoError(t, s.messages(context.Background(), func(text string) { found[text]++ }))
	require.NoError(t, s.previews(context.Background(), func(page, preview string) {
		require.JSONEq(t, `[{"url": "https://a.example/p"}]`, preview)
		pages[page]++
	}))
	for i := 1; i <= many; i++ {
		page := fmt.Sprint("https://a.example/", i)
		want := 0
		if i%7 == 0 {
			want = 1
		}
		require.Equal(t, want, found[page], page)
		require.Equal(t, (i+1)%2, pages[page], page)
	}

	ctx, cancel := context.WithCancel(context.Background())
	rows := 0
	require.ErrorIs(t, s.messages(ctx, func(string) {
		rows++
		cancel()
	}), context.Canceled)
	require.LessOrEqual(t, rows, 2*shownPage)
}

func TestShownE2EPreviews(t *testing.T) {
	s, db := shownE2E(t)
	put := func(hash int, page, kind, data string) {
		_, err := db.Exec(`INSERT INTO linkmetadata (hash, url, "timestamp", type, data) VALUES ($1, $2, 0, $3, $4)`, hash, page, kind, data)
		require.NoError(t, err)
	}
	const images = `{"title": "words", "images": [{"url": "https://a.example/p"}]}`
	put(-5, "https://a.example/one", "opengraph", images)
	put(0, "https://a.example/picture", "image", images)
	put(1, "https://a.example/none", "opengraph", `{"title": "words"}`)
	put(2, "https://a.example/long", "opengraph", `{"images": [{"url": "https://a.example/`+strings.Repeat("a", shownPreview)+`"}]}`)
	put(3, "https://a.example/two", "opengraph", images)
	put(4, "https://a.example/null", "none", "null")

	pages := []string{}
	require.NoError(t, s.previews(context.Background(), func(page, pictures string) {
		pages = append(pages, page)
		require.JSONEq(t, `[{"url": "https://a.example/p"}]`, pictures)
	}))
	require.ElementsMatch(t, []string{"https://a.example/one", "https://a.example/two"}, pages)
}

func TestShownE2EOthers(t *testing.T) {
	s, db := shownE2E(t)
	putPurgeRow(t, db, "channels", map[string]any{"id": "one", "header": "https://a.example/header", "bannerinfo": `{"text": "https://a.example/banner"}`})
	putPurgeRow(t, db, "channels", map[string]any{"id": "two", "header": "words", "purpose": "https://a.example/purpose"})
	putPurgeRow(t, db, "channelbookmarks", map[string]any{"id": "one", "linkurl": "https://a.example/bookmark", "imageurl": "https://a.example/image"})
	putPurgeRow(t, db, "channelbookmarks", map[string]any{"id": "two", "linkurl": "https://a.example/old", "deleteat": 5})
	putPurgeRow(t, db, "drafts", map[string]any{"userid": "one", "message": "www.a.example/draft", "props": "{}", "deleteat": 0})
	putPurgeRow(t, db, "drafts", map[string]any{"userid": "two", "message": "https://a.example/old", "deleteat": 5})
	putPurgeRow(t, db, "scheduledposts", map[string]any{"id": "one", "message": "https://a.example/scheduled", "processedat": 0})
	putPurgeRow(t, db, "scheduledposts", map[string]any{"id": "two", "message": "https://a.example/failed", "processedat": 5, "errorcode": "unknown"})
	putPurgeRow(t, db, "temporaryposts", map[string]any{"postid": "one", "message": "https://a.example/burn"})
	putPurgeRow(t, db, "users", map[string]any{"id": "one", "position": "www.a.example/position"})
	putPurgeRow(t, db, "bots", map[string]any{"userid": "one", "description": "https://a.example/bot"})

	got := []string{}
	require.NoError(t, s.others(context.Background(), func(text string) {
		if text != "" && text != "{}" {
			got = append(got, text)
		}
	}))
	require.ElementsMatch(t, []string{
		"https://a.example/header", "words https://a.example/purpose", `{"text": "https://a.example/banner"}`, "https://a.example/bookmark", "https://a.example/image",
		"www.a.example/draft", "https://a.example/scheduled", "https://a.example/failed", "https://a.example/burn",
		"www.a.example/position", "https://a.example/bot",
	}, got)
}

//go:build history_e2e

package main

// The queries of inactive accounts (inactive_store.go) against a real
// Mattermost database, run as history_e2e_test.go says, whose helpers these
// use:
//
//	go test -tags history_e2e -count=1 -run InactiveE2E -v ./server/
//
// Nothing it does is kept: it works on temporary tables shaped exactly like
// Mattermost's, inside one transaction that is rolled back, and then only
// reads the real ones.

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInactiveE2EWhoHasUsedTheirAccount(t *testing.T) {
	db := historyE2EDatabase(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	for _, table := range []string{"users", "bots", "status", "sessions", "useraccesstokens", "oauthaccessdata", "channelmembers", "posts"} {
		tempLike(t, tx, table)
	}
	user := func(id string, more map[string]any) {
		row := map[string]any{"Id": id, "Username": id, "Email": id + "@example.com", "Roles": "system_user", "CreateAt": 100, "UpdateAt": 200, "DeleteAt": 0}
		for name, value := range more {
			row[name] = value
		}
		insertRow(t, tx, "users", row)
	}
	user("alice", map[string]any{"Roles": "system_user system_admin", "LastLogin": 300})
	user("bob", map[string]any{"Password": "$pbkdf2$x"})
	user("sso", map[string]any{"AuthService": "gitlab", "AuthData": "12"})
	user("empty", map[string]any{"Roles": nil, "Password": nil, "AuthService": nil, "CreateAt": nil, "UpdateAt": nil, "RemoteId": nil})
	user("robot", map[string]any{"Password": ""})
	user("left", map[string]any{"DeleteAt": 5})
	user("elsewhere", map[string]any{"RemoteId": "remote"})
	insertRow(t, tx, "bots", map[string]any{"UserId": "robot", "OwnerId": "alice"})
	insertRow(t, tx, "status", map[string]any{"UserId": "bob", "Status": "offline", "LastActivityAt": 400})
	for i, at := range []int{500, 700, 600} {
		insertRow(t, tx, "sessions", map[string]any{"Id": string(rune('a' + i)), "Token": string(rune('a' + i)), "UserId": "bob", "LastActivityAt": at})
	}

	// Whom a program may be using: a token or a connected app that is good at
	// 1000, and what is not.
	for id, more := range map[string]map[string]any{
		"token":   {"IsActive": true, "ExpiresAt": 0},
		"timed":   {"IsActive": true, "ExpiresAt": 1001},
		"expired": {"IsActive": true, "ExpiresAt": 1000},
		"stopped": {"IsActive": false, "ExpiresAt": 0},
	} {
		user(id, nil)
		row := map[string]any{"Id": "t-" + id, "UserId": id}
		for name, value := range more {
			row[name] = value
		}
		insertRow(t, tx, "useraccesstokens", row)
	}
	for id, until := range map[string]int{"app": 1001, "oldapp": 1000} {
		user(id, nil)
		insertRow(t, tx, "sessions", map[string]any{"Id": "s-" + id, "Token": "s-" + id, "UserId": id, "IsOAuth": true, "ExpiresAt": until, "LastActivityAt": 50})
	}

	// Connected apps whose session is over and gone: one that can sign in
	// again, one that signed in a moment ago, and one that cannot.
	for id, more := range map[string]map[string]any{
		"between": {"RefreshToken": "r1", "ExpiresAt": 900},
		"ahead":   {"RefreshToken": "r2", "ExpiresAt": 5000},
		"once":    {"RefreshToken": "", "ExpiresAt": 900},
	} {
		user(id, nil)
		row := map[string]any{"Token": "o-" + id, "UserId": id, "ClientId": "client"}
		for name, value := range more {
			row[name] = value
		}
		insertRow(t, tx, "oauthaccessdata", row)
	}

	store := sqlOver(tx)
	accounts, err := store.accounts(ctx, "", 1000)
	require.NoError(t, err)
	plain := func(id string) inactiveAccount {
		return inactiveAccount{ID: id, Username: id, Roles: "system_user", CreateAt: 100, UpdateAt: 200}
	}
	robot, token, timed, app, oldApp := plain("robot"), plain("token"), plain("timed"), plain("app"), plain("oldapp")
	robot.Bot, token.Token, timed.Token, app.App = true, true, true, true
	app.SessionAt, oldApp.SessionAt = 50, 50
	between, ahead := plain("between"), plain("ahead")
	between.AppAt, ahead.AppAt = 900, 1000
	require.ElementsMatch(t, []inactiveAccount{
		{ID: "alice", Username: "alice", Roles: "system_user system_admin", CreateAt: 100, UpdateAt: 200, LoginAt: 300},
		{ID: "bob", Username: "bob", Roles: "system_user", Password: true, CreateAt: 100, UpdateAt: 200, StatusAt: 400, SessionAt: 700},
		{ID: "sso", Username: "sso", Roles: "system_user", AuthService: "gitlab", CreateAt: 100, UpdateAt: 200},
		{ID: "empty", Username: "empty"},
		robot, token, timed, plain("expired"), plain("stopped"), app, oldApp,
		between, ahead, plain("once"),
	}, accounts, "nobody deactivated, nobody from another server")

	accounts, err = store.accounts(ctx, "bob", 1000)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, "bob", accounts[0].ID)
	accounts, err = store.accounts(ctx, "left", 1000)
	require.NoError(t, err)
	require.Empty(t, accounts)

	post := func(id, author string, at int, more map[string]any) {
		row := map[string]any{"Id": id, "UserId": author, "CreateAt": at, "Type": "", "Props": "{}"}
		for name, value := range more {
			row[name] = value
		}
		insertRow(t, tx, "posts", row)
	}
	post("p1", "bob", 1000, nil)
	post("p2", "bob", 1100, nil)
	post("p3", "bob", 1200, map[string]any{"Type": "system_join_channel"})
	post("p4", "bob", 1300, map[string]any{"Props": `{"from_webhook":"true"}`})
	post("p5", "bob", 1400, map[string]any{"Props": `{"from_bot":"true"}`})
	post("p6", "bob", 1500, map[string]any{"Props": `{"from_plugin":true}`})
	post("p7", "sso", 900, nil)
	post("p8", "sso", 1000, map[string]any{"Type": "custom_clip", "Props": nil})
	post("p9", "alice", 5000, nil)

	posted, err := store.posted(ctx, 950, []string{"bob", "sso", "empty"})
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"bob": 1100, "sso": 1000}, posted)
	posted, err = store.posted(ctx, 1001, []string{"sso"})
	require.NoError(t, err)
	require.Empty(t, posted)

	for channel, at := range map[string]any{"c1": 800, "c2": 900, "c3": nil} {
		insertRow(t, tx, "channelmembers", map[string]any{"ChannelId": channel, "UserId": "bob", "LastViewedAt": at})
	}
	insertRow(t, tx, "channelmembers", map[string]any{"ChannelId": "c3", "UserId": "sso", "LastViewedAt": nil})
	viewed, err := store.viewed(ctx, []string{"bob", "sso", "empty"})
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"bob": 900, "sso": 0}, viewed)
}

func TestInactiveE2ETheRealTablesCanBeRead(t *testing.T) {
	db := historyE2EDatabase(t)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	store := sqlOver(tx)
	accounts, err := store.accounts(ctx, "", time.Now().UnixMilli())
	require.NoError(t, err)
	ids := make([]string, len(accounts))
	for i, account := range accounts {
		ids[i] = account.ID
	}
	posted, err := store.posted(ctx, 0, ids)
	require.NoError(t, err)
	viewed, err := store.viewed(ctx, ids)
	require.NoError(t, err)
	t.Logf("%d accounts, %d of whom have posted and %d are in a channel", len(accounts), len(posted), len(viewed))
}

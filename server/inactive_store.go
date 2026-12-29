package main

import (
	"context"
	"database/sql"
	"fmt"
)

// The reads of Mattermost's own tables that say who has used their account
// and when. The plugin API has no list of anybody's sessions, so these go the
// way history cleanup's do (history_store.go): through Mattermost's own
// connection to the database, on the master, each read a single SELECT, every
// value a parameter. Nothing here writes: erasing a password and
// deactivating go through the plugin API.
//
// The columns read: Users (Id, Username, Roles, AuthService, CreateAt,
// UpdateAt, LastLogin, DeleteAt, RemoteId, and whether Password is empty), Bots
// (UserId), Status (UserId, LastActivityAt), Sessions (UserId, LastActivityAt,
// IsOAuth, ExpiresAt), UserAccessTokens (UserId, IsActive, ExpiresAt),
// OAuthAccessData (UserId, ExpiresAt, and whether RefreshToken is empty), Posts
// (UserId, CreateAt, Type, Props) and ChannelMembers (UserId, LastViewedAt).
// inactive_e2e_test.go runs every query against a real Mattermost database.

// inactiveStore is every read the feature makes of the database. historySQL
// is the one that runs; the tests use a table in memory.
type inactiveStore interface {
	// accounts are the active accounts that sign in on this server, bots
	// too: nobody from another server's shared channels. With an id, only
	// that one. now decides which tokens and sessions are still good.
	accounts(ctx context.Context, id string, now int64) ([]inactiveAccount, error)

	// posted is when each of these people last posted something themselves,
	// since a time: not through a webhook, a bot or a plugin, and not
	// Mattermost's own "joined the channel".
	posted(ctx context.Context, since int64, ids []string) (map[string]int64, error)

	// viewed is when each of these people last opened a channel, at the
	// earliest: Mattermost keeps the time of the newest message in it then.
	// It outlives their sessions, and does not go by their status.
	viewed(ctx context.Context, ids []string) (map[string]int64, error)
}

const inactiveNotPostgres = "This works only with PostgreSQL, and this server's database is %s."

// inactiveDatabaseProblem is why this database cannot be read, or "".
func (p *Plugin) inactiveDatabaseProblem() string {
	name, postgres := p.databaseName()
	if postgres {
		return ""
	}

	return fmt.Sprintf(inactiveNotPostgres, name)
}

// inactiveAccountsSQL: $1 an id, or "" for everybody, $2 now. A connected app
// that can sign in again without its owner is in OAuthAccessData also after its
// session is over and gone, until somebody takes the app away.
const inactiveAccountsSQL = `SELECT u.Id, u.Username, COALESCE(u.Roles, ''), COALESCE(u.AuthService, ''),
	EXISTS (SELECT 1 FROM Bots b WHERE b.UserId = u.Id),
	COALESCE(u.Password, '') <> '',
	EXISTS (SELECT 1 FROM UserAccessTokens t WHERE t.UserId = u.Id AND t.IsActive AND (COALESCE(t.ExpiresAt, 0) = 0 OR t.ExpiresAt > $2)),
	EXISTS (SELECT 1 FROM Sessions o WHERE o.UserId = u.Id AND o.IsOAuth AND (COALESCE(o.ExpiresAt, 0) = 0 OR o.ExpiresAt > $2)),
	LEAST(COALESCE((SELECT MAX(d.ExpiresAt) FROM OAuthAccessData d WHERE d.UserId = u.Id AND COALESCE(d.RefreshToken, '') <> ''), 0), $2),
	COALESCE(u.CreateAt, 0), COALESCE(u.UpdateAt, 0), COALESCE(u.LastLogin, 0),
	COALESCE(s.LastActivityAt, 0),
	COALESCE((SELECT MAX(x.LastActivityAt) FROM Sessions x WHERE x.UserId = u.Id), 0)
FROM Users u
LEFT JOIN Status s ON s.UserId = u.Id
WHERE u.DeleteAt = 0 AND COALESCE(u.RemoteId, '') = '' AND ($1 = '' OR u.Id = $1)`

func (s historySQL) accounts(ctx context.Context, id string, now int64) ([]inactiveAccount, error) {
	var accounts []inactiveAccount
	err := s.query(ctx, func(rows *sql.Rows) error {
		var a inactiveAccount
		if err := rows.Scan(&a.ID, &a.Username, &a.Roles, &a.AuthService, &a.Bot, &a.Password, &a.Token, &a.App, &a.AppAt, &a.CreateAt, &a.UpdateAt, &a.LoginAt, &a.StatusAt, &a.SessionAt); err != nil {
			return err
		}
		accounts = append(accounts, a)

		return nil
	}, inactiveAccountsSQL, id, now)

	return accounts, err
}

// inactivePostedSQL is built for n people: $1 since when, $2 on their ids.
func inactivePostedSQL(n int) string {
	return `SELECT UserId, MAX(CreateAt)
FROM Posts
WHERE CreateAt >= $1 AND UserId IN (` + placeholders(2, n) + `)
	AND LEFT(COALESCE(Type, ''), 7) <> 'system_'
	AND COALESCE(Props->>'from_webhook', '') <> 'true'
	AND COALESCE(Props->>'from_bot', '') <> 'true'
	AND COALESCE(Props->>'from_plugin', '') <> 'true'
GROUP BY UserId`
}

func (s historySQL) posted(ctx context.Context, since int64, ids []string) (map[string]int64, error) {
	if len(ids) == 0 {
		return map[string]int64{}, nil
	}

	return s.newest(ctx, inactivePostedSQL(len(ids)), append([]any{since}, stringArgs(ids)...)...)
}

// inactiveViewedSQL is built for n people, $1 on their ids.
func inactiveViewedSQL(n int) string {
	return `SELECT UserId, COALESCE(MAX(LastViewedAt), 0)
FROM ChannelMembers
WHERE UserId IN (` + placeholders(1, n) + `)
GROUP BY UserId`
}

func (s historySQL) viewed(ctx context.Context, ids []string) (map[string]int64, error) {
	if len(ids) == 0 {
		return map[string]int64{}, nil
	}

	return s.newest(ctx, inactiveViewedSQL(len(ids)), stringArgs(ids)...)
}

// newest reads rows of an id and a time.
func (s historySQL) newest(ctx context.Context, query string, args ...any) (map[string]int64, error) {
	newest := map[string]int64{}
	err := s.query(ctx, func(rows *sql.Rows) error {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		newest[id] = at

		return nil
	}, query, args...)

	return newest, err
}

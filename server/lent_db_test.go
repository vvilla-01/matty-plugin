package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// lentFake is a database that, like the plugin's driver, never hears that a
// context has ended: a slow query answers only when it is broken off by name.
type lentFake struct {
	mu   sync.Mutex
	slow map[string]chan struct{}
	read int
	bad  int
	last error
}

func (f *lentFake) Connect(context.Context) (driver.Conn, error) {
	return &lentFakeConn{f: f}, nil
}

func (f *lentFake) Driver() driver.Driver { return nil }

type lentFakeConn struct{ f *lentFake }

func (c *lentFakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no") }
func (c *lentFakeConn) Close() error                        { return nil }
func (c *lentFakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("no transactions") }

func (c *lentFakeConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	for name, slow := range c.f.slow {
		if strings.Contains(query, "pg_cancel_backend") && strings.Contains(query, name) {
			close(slow)
			delete(c.f.slow, name)
		}
	}

	return driver.RowsAffected(1), nil
}

func (c *lentFakeConn) QueryContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if ctx.Done() != nil {
		return nil, errors.New("a step that has begun may be over before the database is")
	}
	c.f.mu.Lock()
	if c.f.bad > 0 {
		c.f.bad--
		c.f.mu.Unlock()
		return nil, driver.ErrBadConn
	}
	if !strings.HasSuffix(query, "slow") {
		c.f.mu.Unlock()
		return &lentFakeRows{f: c.f}, nil
	}
	slow := make(chan struct{})
	c.f.slow[query[:strings.Index(query, "*/")]] = slow
	c.f.mu.Unlock()
	<-slow

	return nil, errors.New("canceling statement due to user request")
}

type lentFakeRows struct {
	f  *lentFake
	at int
}

func (r *lentFakeRows) Columns() []string { return []string{"n"} }

func (r *lentFakeRows) Close() error {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.read++

	return nil
}

func (r *lentFakeRows) Next(row []driver.Value) error {
	if r.at++; r.at > 3 {
		if r.f.last != nil {
			return r.f.last
		}
		return errors.New("the last row is gone")
	}
	row[0] = int64(r.at)

	return nil
}

func (f *lentFake) atWork() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.slow)
}

// The plugin's end breaks off what the cards read, and waits for it, or the
// answer would be left on a connection that Mattermost goes on using. The steps
// of a job are left to the job's own end.
func TestThePluginsEndLeavesNothingInTheDatabase(t *testing.T) {
	fake := &lentFake{slow: map[string]chan struct{}{}}
	l := &lentDB{db: sql.OpenDB(fake)}
	none := func(*sql.Rows) error { return nil }
	job, stop := context.WithCancel(duringJob(context.Background()))
	defer stop()
	card, night := make(chan error, 1), make(chan error, 1)
	go func() { card <- l.query(context.Background(), none, "slow") }()
	go func() { night <- l.query(job, none, "slow") }()
	require.Eventually(t, func() bool { return fake.atWork() == 2 }, 5*time.Second, time.Millisecond)

	l.end()
	require.ErrorIs(t, <-card, context.Canceled)
	require.Equal(t, 1, fake.atWork())
	require.ErrorIs(t, l.query(context.Background(), none, "slow"), errLentOver)
	require.False(t, l.rest(20*time.Millisecond))
	require.ErrorContains(t, l.query(job, none, "quick"), "the last row is gone")

	stop()
	require.ErrorIs(t, <-night, context.Canceled)
	require.True(t, l.rest(time.Second))
	require.Zero(t, fake.atWork())
	require.ErrorIs(t, l.query(job, none, "slow"), context.Canceled)

	l.begin()
	require.ErrorContains(t, l.query(context.Background(), none, "quick"), "the last row is gone")
	require.Equal(t, 2, fake.read)
}

// A step comes back only with its answer read or closed, whatever ends it.
func TestAStepNeverLeavesItsAnswer(t *testing.T) {
	fake := &lentFake{slow: map[string]chan struct{}{}}
	l := &lentDB{db: sql.OpenDB(fake)}
	enough := errors.New("enough")
	require.ErrorIs(t, l.query(context.Background(), func(*sql.Rows) error { return enough }, "quick"), enough)
	require.Equal(t, 1, fake.read)

	// Ended in the middle of the rows, the rest is left to Close: every row is a
	// call, and there may be very many.
	ctx, cancel := context.WithCancel(context.Background())
	rows := 0
	require.ErrorIs(t, l.query(ctx, func(*sql.Rows) error {
		rows++
		cancel()
		return nil
	}, "quick"), context.Canceled)
	require.Equal(t, 1, rows)
	require.Equal(t, 2, fake.read)

	// Connections that died while nobody looked are passed by.
	quick := func(*sql.Rows) error {
		rows++
		return nil
	}
	fake.bad = 2
	require.ErrorContains(t, l.query(context.Background(), quick, "quick"), "the last row is gone")
	fake.bad = 3
	require.ErrorIs(t, l.query(context.Background(), quick, "quick"), driver.ErrBadConn)
	fake.bad = 0

	// But one that is lost in the middle of an answer does not begin it again.
	rows, fake.last = 0, driver.ErrBadConn
	require.ErrorIs(t, l.query(context.Background(), quick, "quick"), errLentLost)
	require.Equal(t, 3, rows)
}

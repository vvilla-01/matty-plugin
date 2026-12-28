package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	shared "github.com/mattermost/mattermost/server/public/shared/driver"
)

// Mattermost's own database, as this plugin may use it: History cleanup, Inactive
// accounts and the copies of pictures (keep_pictures_unused.go) read it, Database
// cleanup removes from it.
//
// A plugin's connection to the database is one of Mattermost's own, lent.
// Mattermost takes it back as it is when the plugin ends, and goes on using it:
//
//   - With a transaction open on it, what Mattermost writes there next is lost.
//     So there are none: every step is one statement, or one message of several
//     that PostgreSQL carries out as one (purgeSQL.call).
//   - With an answer on it that nobody has read to its end, Mattermost's next
//     statement there fails. So a step is never left: when its context ends, or
//     the plugin does, the database is asked to break it off, and what it still
//     answers is read. The plugin's driver cannot do that by itself, as no
//     context reaches the other side of it.
//
// That leaves a plugin that is killed in the middle of a read. What changes
// anything is sent with Exec, whose answer Mattermost's own side reads whole.

const (
	// lentCancelEvery is how often the database is asked to break off a step.
	lentCancelEvery = 200 * time.Millisecond

	// lentEndWait is how long the plugin's end waits for steps that are not a
	// job's.
	lentEndWait = 2 * time.Second

	// lentTries is how many connections a step tries. One that has died, as
	// after a restart of the database, is found out only when it is used, and
	// the pool keeps two.
	lentTries = 3
)

var errLentOver = errors.New("the plugin is stopping")

// lentDB is the plugin's one handle on Mattermost's database: the master, through
// the plugin driver.
type lentDB struct {
	db *sql.DB

	mu    sync.Mutex
	over  bool
	last  int
	steps map[int]lentStep
}

type lentStep struct {
	job    bool
	cancel context.CancelFunc
}

type lentJob struct{}

// duringJob marks the context of a job that has an end of its own: the plugin's
// end leaves its steps to that.
func duringJob(ctx context.Context) context.Context {
	return context.WithValue(ctx, lentJob{}, true)
}

var errNoDriver = errors.New("the plugin has no database driver")

// mattermostDB is Mattermost's database.
func (p *Plugin) mattermostDB() (*lentDB, error) {
	if p.Driver == nil {
		return nil, errNoDriver
	}

	l := &p.lent
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		l.db = sql.OpenDB(shared.NewConnector(p.Driver, true))
	}

	return l, nil
}

// begin is the plugin's start.
func (l *lentDB) begin() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.over = false
}

// end is the beginning of the plugin's end: every step that is not a job's is
// broken off, and none begins any more.
func (l *lentDB) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.over = true
	for _, step := range l.steps {
		if !step.job {
			step.cancel()
		}
	}
}

// rest waits until no step is under way, for so long at most, and is whether
// that came.
func (l *lentDB) rest(wait time.Duration) bool {
	for until := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		l.mu.Lock()
		steps := len(l.steps)
		l.mu.Unlock()
		if steps == 0 || time.Now().After(until) {
			return steps == 0
		}
	}
}

func (l *lentDB) enter(ctx context.Context) (context.Context, func(), error) {
	job, _ := ctx.Value(lentJob{}).(bool)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over && !job {
		return nil, nil, errLentOver
	}
	ctx, cancel := context.WithCancel(ctx)
	if l.steps == nil {
		l.steps = map[int]lentStep{}
	}
	l.last++
	at := l.last
	l.steps[at] = lentStep{job: job, cancel: cancel}

	return ctx, func() {
		cancel()
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.steps, at)
	}, nil
}

// lentConn is what a step has of a connection. The end of the step's context goes
// no further than here: were it to reach the connection, the step would be over
// before the database is.
type lentConn struct {
	conn *sql.Conn
}

func (c lentConn) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.conn.QueryContext(context.WithoutCancel(ctx), query, args...)
}

func (c lentConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(context.WithoutCancel(ctx), query, args...)
}

// do hands send a connection for one step, and a name that the step's text has
// to begin with. It comes back when the step has ended: when ctx ends before,
// the database is asked, over another connection, to break off what has that
// name. send reads the answer to its end or closes it, which does the same.
func (l *lentDB) do(ctx context.Context, send func(ctx context.Context, conn lentConn, name string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, done, err := l.enter(ctx)
	if err != nil {
		return err
	}
	defer done()

	for range lentTries {
		if err = l.try(ctx, send); !errors.Is(err, driver.ErrBadConn) {
			break
		}
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	return err
}

func (l *lentDB) try(ctx context.Context, send func(ctx context.Context, conn lentConn, name string) error) error {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	name := "/* matty " + model.NewId() + " */ "
	over, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		select {
		case <-over:
			return
		case <-ctx.Done():
		}
		for {
			_, _ = l.db.ExecContext(context.WithoutCancel(ctx), `SELECT pg_cancel_backend(pid) FROM pg_stat_activity
WHERE pid <> pg_backend_pid() AND state = 'active' AND starts_with(query, '`+name+`')`)
			select {
			case <-over:
				return
			case <-time.After(lentCancelEvery):
			}
		}
	}()
	// The connection is given back, for others' statements, only when nobody is
	// about to break off what is done on it any more.
	defer func() {
		close(over)
		<-ended
	}()

	return send(ctx, lentConn{conn}, name)
}

// query runs a query, with its parameters if it has any, and hands each row to
// scan.
func (l *lentDB) query(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
	return l.do(ctx, func(ctx context.Context, conn lentConn, name string) error {
		return scanRows(ctx, conn, scan, name+query, args...)
	})
}

var errLentLost = errors.New("the connection to the database was lost in the middle of an answer")

// scanRows hands each row that a query answers to scan. When ctx ends in between,
// the rows that are still to come are left to Close, which has Mattermost's side
// read them at once: over the plugin's driver, every row is a call.
func scanRows(ctx context.Context, from interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := from.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	given := false
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		given = true
		if err := scan(rows); err != nil {
			return err
		}
	}
	// A step is tried again when its connection was dead, but not when scan has
	// had some of the rows.
	if err = rows.Err(); given && errors.Is(err, driver.ErrBadConn) {
		return errLentLost
	}

	return err
}

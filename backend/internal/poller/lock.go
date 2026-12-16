package poller

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/clock"
)

// LockKey is the advisory lock that makes the poller a single instance.
// Any fixed 64-bit number works; this one spells "contrail" in ASCII.
const LockKey int64 = 0x636f6e747261696c

// LockRetry is how often a waiting poller tries the lock again.
const LockRetry = 10 * time.Second

// Lock is the held advisory lock.
//
// A PostgreSQL advisory lock is an application-defined lock on a number:
// the database only promises that one session holds it at a time. A
// session-level lock belongs to the connection that took it and is
// released when that connection closes, even if the process crashes. That
// is why it lives on a dedicated connection and not on the pool: a pool
// hands connections to whoever asks next, and the lock would go with it.
type Lock struct {
	conn    *pgx.Conn
	metrics *Metrics
}

// AcquireLock connects with connect and takes the lock, trying again every
// LockRetry while another poller holds it. It returns ctx.Err() if ctx ends
// first.
func AcquireLock(ctx context.Context, connect func(context.Context) (*pgx.Conn, error),
	clk clock.Clock, log *slog.Logger, m *Metrics) (*Lock, error) {
	m.setLock(false)
	conn, err := connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock connection: %w", err)
	}
	timer := clk.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			closeConn(conn)
			return nil, ctx.Err()
		case <-timer.C():
		}
		var ok bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", LockKey).Scan(&ok); err != nil {
			closeConn(conn)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("try advisory lock: %w", err)
		}
		if ok {
			m.setLock(true)
			log.InfoContext(ctx, "advisory lock acquired")
			return &Lock{conn: conn, metrics: m}, nil
		}
		log.InfoContext(ctx, "another poller holds the lock", "retry_in", LockRetry.String())
		timer.Reset(LockRetry)
	}
}

// Alive checks that the lock's connection still works. If it died (the
// database restarted), the lock is gone too.
func (l *Lock) Alive(ctx context.Context) error { return l.conn.Ping(ctx) }

// Release closes the connection, which releases the lock.
func (l *Lock) Release() {
	closeConn(l.conn)
	l.metrics.setLock(false)
}

func closeConn(c *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.Close(ctx)
}

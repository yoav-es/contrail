package stream

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Channel is the NOTIFY channel the poller signals after every committed
// successful poll (internal/poller/write.go); the payload is poll_runs.id.
const Channel = "positions"

// Beginner starts transactions; *pgxpool.Pool satisfies it.
type Beginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// PGReader reads the picture from PostgreSQL.
type PGReader struct {
	DB    Beginner
	Clock clock.Clock // nil: the real clock
}

// Read reads the latest successful poll, the aircraft and the status
// inside one REPEATABLE READ, read-only transaction: all three see the
// same moment, so the poll_id always matches the aircraft it labels.
func (r PGReader) Read(ctx context.Context) (*Picture, error) {
	tx, err := r.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	// Rollback after a read-only transaction just ends it.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	svc := live.NewService(store.New(tx), r.Clock)
	status, err := svc.Status(ctx)
	if err != nil {
		return nil, err
	}
	pollID, source, err := svc.LatestOkPoll(ctx)
	if err != nil {
		return nil, err
	}
	list, err := svc.Recent(ctx, live.PictureMaxAge, live.PictureLimit)
	if err != nil {
		return nil, err
	}
	return NewPicture(model.LiveSnapshot{
		PollID:    pollID,
		AsOf:      list.AsOf,
		Source:    source,
		Simulated: source != nil && live.Simulated(*source),
		Truncated: list.Truncated,
		Items:     list.Items,
	}, status)
}

// PGListener opens dedicated LISTEN connections. A LISTEN belongs to one
// database session, so it can't use a pooled connection (the pool would
// hand that session to other queries and could close it at any time).
type PGListener struct {
	// Connect opens a new, unpooled connection.
	Connect func(ctx context.Context) (*pgx.Conn, error)
}

// Listen connects and runs LISTEN.
func (l PGListener) Listen(ctx context.Context) (Conn, error) {
	c, err := l.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	// The channel is a constant identifier, so it is safe in the SQL text
	// (LISTEN takes no bind parameters).
	if _, err := c.Exec(ctx, "LISTEN "+Channel); err != nil {
		_ = c.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("listen: %w", err)
	}
	return pgConn{c}, nil
}

type pgConn struct{ c *pgx.Conn }

// Wait blocks in WaitForNotification: pgx reads the connection until the
// server sends a notification, the connection breaks (for example
// pg_terminate_backend) or ctx ends.
func (p pgConn) Wait(ctx context.Context) (string, error) {
	n, err := p.c.WaitForNotification(ctx)
	if err != nil {
		return "", err
	}
	return n.Payload, nil
}

func (p pgConn) Close(ctx context.Context) error { return p.c.Close(ctx) }

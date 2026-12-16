// Package testdb starts a real, migrated PostGIS for integration tests.
//
//	pool := testdb.Start(t)                                  // empty schema
//	pool := testdb.Start(t, testdb.WithFixture("static_small")) // + fixture rows
//
// Each call starts its own container (about 5-10s). To share one per package,
// call Start once from a TestMain or a sync.Once helper. Tests are skipped under
// `go test -short`.
package testdb

import (
	"context"
	"embed"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/yoav-es/contrail/backend/internal/migrations"
)

// Image is the PostGIS image used in docker-compose.yml. Keep them in sync.
const Image = "postgis/postgis:17-3.5"

//go:embed fixtures/*.sql
var fixtures embed.FS

type options struct {
	fixtures []string
}

// Option configures Start.
type Option func(*options)

// WithFixture loads fixtures/<name>.sql after migrating. Can be repeated.
func WithFixture(name string) Option {
	return func(o *options) { o.fixtures = append(o.fixtures, name) }
}

// Start returns a pool connected to a fresh database with all migrations
// applied. The container is removed when the test ends.
func Start(t testing.TB, opts ...Option) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test; needs Docker (skipped with -short)")
	}

	var o options
	for _, opt := range opts {
		opt(&o)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	ctr, err := postgres.Run(ctx, Image,
		postgres.WithDatabase("contrail_test"),
		postgres.WithUsername("dummy1"),
		postgres.WithPassword("dummy1"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("testdb: start postgis: %v", err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("testdb: connection string: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("testdb: pool: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := migrate(ctx, pool); err != nil {
		t.Fatalf("testdb: %v", err)
	}
	for _, name := range o.fixtures {
		if err := load(ctx, pool, name); err != nil {
			t.Fatalf("testdb: %v", err)
		}
	}
	return pool
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	// goose needs database/sql; OpenDBFromPool adapts the pgx pool.
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	if _, err := migrations.Up(ctx, db); err != nil {
		return err
	}
	return nil
}

func load(ctx context.Context, pool *pgxpool.Pool, name string) error {
	sql, err := fixtures.ReadFile("fixtures/" + name + ".sql")
	if err != nil {
		return fmt.Errorf("fixture %q: %w", name, err)
	}
	// Exec without arguments uses the simple protocol, which allows
	// several statements in one string.
	if _, err := pool.Exec(ctx, string(sql)); err != nil {
		return fmt.Errorf("load fixture %q: %w", name, err)
	}
	return nil
}

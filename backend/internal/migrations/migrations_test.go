package migrations

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// PostGISImage is the same image docker-compose.yml uses.
const PostGISImage = "postgis/postgis:17-3.5"

// Integration test: starts a real PostGIS in Docker, runs the migrations
// and checks the extensions exist. Skipped with `go test -short`.
func TestUpOnRealPostGIS(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	ctr, err := postgres.Run(ctx, PostGISImage,
		postgres.WithDatabase("contrail_test"),
		postgres.WithUsername("dummy1"),
		postgres.WithPassword("dummy1"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgis: %v", err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	n, err := Up(ctx, db)
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if n == 0 {
		t.Fatal("expected at least one migration to run")
	}

	// Running again must be a no-op.
	if n, err := Up(ctx, db); err != nil || n != 0 {
		t.Fatalf("second Up: n=%d err=%v, want 0, nil", n, err)
	}

	for _, ext := range []string{"postgis", "pg_trgm"} {
		var found bool
		err := db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = $1)`, ext).Scan(&found)
		if err != nil || !found {
			t.Errorf("extension %s: found=%v err=%v", ext, found, err)
		}
	}
}

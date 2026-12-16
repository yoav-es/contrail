// Command migrate applies database migrations and exits.
// Compose runs it once before the api starts.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/yoav-es/contrail/backend/internal/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run() error {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fmt.Errorf("DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// goose works with database/sql; the pgx stdlib adapter provides that.
	db, err := sql.Open("pgx", url)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = db.Close() }() // nothing useful to do if closing fails

	n, err := migrations.Up(ctx, db)
	if err != nil {
		return err
	}
	fmt.Printf("migrate: applied %d migration(s)\n", n)
	return nil
}

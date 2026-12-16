// Command importer loads the static reference data (OurAirports and
// OpenFlights) into PostgreSQL, then exits.
//
//	importer [-data-dir DIR] [-offline]
//
// The behaviour contract is docs/specs/importer.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/yoav-es/contrail/backend/internal/config"
	"github.com/yoav-es/contrail/backend/internal/db"
	"github.com/yoav-es/contrail/backend/internal/importer"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "importer:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("importer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "./data", "directory holding the source files")
	offline := fs.Bool("offline", false, "don't download; import the files already in -data-dir")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.FromEnv(os.LookupEnv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	rep, err := importer.Run(ctx, pool, importer.Options{
		DataDir: *dataDir,
		Offline: *offline,
		Log:     log,
	})
	if err != nil {
		return err
	}
	for _, s := range rep.Sources {
		_, _ = fmt.Fprintf(stdout, "importer: %s loaded=%d rejected=%d\n", s.Source, s.Loaded, s.Rejected)
	}
	return nil
}

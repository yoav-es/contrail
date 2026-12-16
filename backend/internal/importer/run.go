package importer

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Options configures Run. The zero value of each field has a default.
type Options struct {
	DataDir    string       // default "./data"
	Offline    bool         // don't download; use the files in DataDir
	Sources    []Source     // default DefaultSources(); must cover all six paths
	HTTPClient *http.Client // default: 2-minute timeout
	Log        *slog.Logger // default: discard

	// beforeCommit runs inside the data transaction just before COMMIT.
	// Tests use it to force a failure after everything was written.
	beforeCommit func(context.Context, pgx.Tx) error
}

// SourceReport is the outcome for one source file.
type SourceReport struct {
	Source   string
	Status   string // "succeeded" or "skipped"
	Loaded   int
	Rejected int
}

// Report is the outcome of a successful Run.
type Report struct {
	Skipped bool
	Sources []SourceReport // in Options.Sources order
}

// Run downloads (unless Offline), checks checksums and either skips or
// fully replaces the static data. See docs/specs/importer.md.
func Run(ctx context.Context, pool *pgxpool.Pool, opt Options) (Report, error) {
	opt = withDefaults(opt)
	if err := checkSources(opt.Sources); err != nil {
		return Report{}, err
	}

	if !opt.Offline {
		opt.Log.Info("downloading", "dir", opt.DataDir, "files", len(opt.Sources))
		if err := download(ctx, opt.HTTPClient, opt.DataDir, opt.Sources); err != nil {
			return Report{}, err
		}
	}
	sums, err := checksums(opt.DataDir, opt.Sources)
	if err != nil {
		return Report{}, err
	}

	prev, err := lastSucceeded(ctx, pool)
	if err != nil {
		return Report{}, err
	}
	if unchanged(opt.Sources, sums, prev) {
		if _, err := insertRuns(ctx, pool, opt.Sources, sums, "skipped"); err != nil {
			return Report{}, err
		}
		opt.Log.Info("skipped: all checksums match the last succeeded run")
		rep := Report{Skipped: true}
		for _, s := range opt.Sources {
			rep.Sources = append(rep.Sources, SourceReport{Source: s.Path, Status: "skipped"})
		}
		return rep, nil
	}

	runIDs, err := insertRuns(ctx, pool, opt.Sources, sums, "running")
	if err != nil {
		return Report{}, err
	}
	c := newCollector()
	err = importAll(ctx, pool, opt, c, runIDs)
	if err != nil {
		// WithoutCancel: if ctx was cancelled (Ctrl+C), we still want to
		// record the failure, so use a context that ignores that.
		markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if mErr := markFailed(markCtx, pool, runIDs); mErr != nil {
			opt.Log.Error("could not mark runs failed", "err", mErr)
		}
		return Report{}, err
	}

	rep := Report{}
	for _, s := range opt.Sources {
		rep.Sources = append(rep.Sources, SourceReport{
			Source: s.Path, Status: "succeeded", Loaded: c.loaded[s.Path], Rejected: c.rejected[s.Path],
		})
	}
	logSummary(opt.Log, rep, c)
	return rep, nil
}

func withDefaults(opt Options) Options {
	if opt.DataDir == "" {
		opt.DataDir = "./data"
	}
	if opt.Sources == nil {
		opt.Sources = DefaultSources()
	}
	if opt.HTTPClient == nil {
		opt.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	return opt
}

func checkSources(sources []Source) error {
	have := map[string]bool{}
	for _, s := range sources {
		have[s.Path] = true
	}
	for _, p := range []string{PathCountries, PathAirports, PathAirlines, PathRoutes, PathPlanes, PathCountryMap} {
		if !have[p] {
			return fmt.Errorf("%w: %s", errMissingSources, p)
		}
	}
	return nil
}

// unchanged reports whether every file matches its last succeeded checksum.
func unchanged(sources []Source, sums, prev map[string]string) bool {
	for _, s := range sources {
		if p, ok := prev[s.Path]; !ok || p != sums[s.Path] {
			return false
		}
	}
	return true
}

// importAll parses every file, then loads the result in one transaction.
// Order matters: airports need countries, airlines need both country files,
// routes need airlines and airports.
func importAll(ctx context.Context, pool *pgxpool.Pool, opt Options, c *collector, runIDs map[string]int64) error {
	ds := &dataset{}
	countrySet := map[string]bool{}
	var countryMap map[string]string

	parse := func(path string, fn func(io.Reader) error) error {
		f, err := openSource(opt.DataDir, path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		return fn(f)
	}
	steps := []struct {
		path string
		fn   func(io.Reader) error
	}{
		{PathCountries, func(r io.Reader) (err error) {
			ds.countries, err = parseCountries(r, c)
			for _, k := range ds.countries {
				countrySet[k.Code] = true
			}
			return err
		}},
		{PathCountryMap, func(r io.Reader) (err error) {
			countryMap, err = parseCountryMap(r, c)
			return err
		}},
		{PathAirports, func(r io.Reader) (err error) {
			ds.airports, err = parseAirports(r, countrySet, c)
			dedupeAirportIATA(ds.airports, c)
			return err
		}},
		{PathPlanes, func(r io.Reader) (err error) {
			ds.planes, err = parsePlanes(r, c)
			return err
		}},
		{PathAirlines, func(r io.Reader) (err error) {
			ds.airlines, err = parseAirlines(r, countryMap, countrySet, c)
			return err
		}},
		{PathRoutes, func(r io.Reader) (err error) {
			ds.routes, err = parseRoutes(r, newRouteIndex(ds.airlines, ds.airports), c)
			return err
		}},
	}
	for _, s := range steps {
		if err := parse(s.path, s.fn); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	opt.Log.Info("parsed", "issues", len(c.issues))
	return load(ctx, pool, ds, c, runIDs, opt.beforeCommit)
}

func logSummary(log *slog.Logger, rep Report, c *collector) {
	for _, s := range rep.Sources {
		log.Info("source loaded", "source", s.Source, "loaded", s.Loaded, "rejected", s.Rejected)
	}
	byKind := map[string]int{}
	for _, is := range c.issues {
		byKind[is.Kind]++
	}
	for kind, n := range byKind {
		log.Info("issues", "kind", kind, "count", n)
	}
}

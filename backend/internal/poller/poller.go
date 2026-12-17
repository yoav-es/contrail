// Package poller runs the live ingestion loop (docs/specs/live-ingestion.md
// §3-§4): fetch from a PositionSource, drop what may not be stored
// (docs/specs/live-sources.md §5), optionally record it (§6), store the
// snapshot in one transaction, pace the next poll, and keep the positions
// partitions and retention in order. cmd/poller wires it to the
// environment.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/live"
)

// RetentionEvery is how often retention runs after the startup run.
const RetentionEvery = time.Hour

// Config configures a Poller. Source, Pacing and FetchTimeout are
// required; the rest have defaults.
type Config struct {
	Source live.PositionSource
	BBox   live.BBox
	// Pacing.CreditsPerPoll 0 means automatic: the source's
	// live.Coster for BBox if it has one, else 1.
	Pacing       Pacing
	FetchTimeout time.Duration
	Retention    time.Duration

	// Filter, if set, drops states that may not be stored (privacy).
	Filter live.Filter
	// Recorder, if set, gets every snapshot after filtering. Its errors
	// are logged and counted, never fatal.
	Recorder live.Recorder

	Clock   clock.Clock    // default clock.Real
	Metrics *Metrics       // nil records nothing
	Log     *slog.Logger   // default slog.Default()
	Jitter  func() float64 // uniform in [-1, 1]; default math/rand
	// Lock, if set, is checked before every poll; if its connection died
	// the lock is gone and Run returns an error.
	Lock interface{ Alive(context.Context) error }
	// AfterPoll, if set, is called after each poll once the next timer is
	// armed. Tests use it to step the loop with a fake clock.
	AfterPoll func(Report)
}

// Report describes one finished poll.
type Report struct {
	Status    string // ok, rate_limited, error ("" if aborted by shutdown)
	Err       error
	PollRunID int64 // 0 for failures
	Positions int64 // rows written to positions (= poll_runs.aircraft_count)
	Aircraft  int64 // aircraft rows inserted or updated
	Delay     time.Duration
}

// Poller is the ingestion loop.
type Poller struct {
	db    DB
	cfg   Config
	pacer *pacer
}

// New returns a Poller writing to db.
func New(db DB, cfg Config) *Poller {
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Jitter == nil {
		cfg.Jitter = func() float64 { return rand.Float64()*2 - 1 }
	}
	cfg.Pacing.CreditsPerPoll = creditsPerPoll(cfg.Pacing.CreditsPerPoll, cfg.Source, cfg.BBox)
	return &Poller{db: db, cfg: cfg, pacer: newPacer(cfg.Pacing, cfg.Jitter)}
}

// Run polls until ctx is cancelled, then returns nil. It runs retention
// first (before the first poll), then every RetentionEvery in a goroutine.
//
// Cancelling ctx is how the whole poller stops: the context is passed to
// every fetch and query, so an in-flight one is abandoned at once (pgx
// cancels the query on the server and the deferred Rollback undoes the
// transaction), and the select below wakes up on ctx.Done().
func (p *Poller) Run(ctx context.Context) error {
	p.retention(ctx)

	var wg sync.WaitGroup
	defer wg.Wait() // don't return while the retention goroutine still runs
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := p.cfg.Clock.NewTimer(RetentionEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C():
				p.retention(ctx)
				t.Reset(RetentionEvery)
			}
		}
	}()

	// One timer, re-armed after every poll with the delay pacing chose.
	// Reset (rather than time.Sleep or a Ticker) lets each wait have a
	// different length and still be interrupted by ctx; the first poll is
	// immediate because the timer starts at 0.
	timer := p.cfg.Clock.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C():
		}
		if p.cfg.Lock != nil {
			lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := p.cfg.Lock.Alive(lctx)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("advisory lock connection lost: %w", err)
			}
		}
		r := p.Poll(ctx)
		if ctx.Err() != nil {
			return nil
		}
		timer.Reset(r.Delay)
		if p.cfg.AfterPoll != nil {
			p.cfg.AfterPoll(r)
		}
	}
}

// creditsPerPoll resolves the automatic setting (live-sources.md §4). The
// type assertion src.(live.Coster) asks whether the value in the interface
// also has the Coster method; ok is false, not a panic, when it doesn't.
func creditsPerPoll(configured int, src live.PositionSource, area live.BBox) int {
	if configured > 0 {
		return configured
	}
	if c, ok := src.(live.Coster); ok {
		return max(1, c.CreditsPerPoll(area))
	}
	return 1
}

// CreditsPerPoll is what pacing assumes one poll costs.
func (p *Poller) CreditsPerPoll() int { return p.cfg.Pacing.CreditsPerPoll }

func (p *Poller) retention(ctx context.Context) {
	res, err := RunRetention(ctx, p.db, p.cfg.Clock.Now(), p.cfg.Retention)
	if err != nil {
		if ctx.Err() == nil {
			p.cfg.Log.ErrorContext(ctx, "retention failed", "err", err)
		}
		return
	}
	p.cfg.Metrics.setPartitions(res.Partitions)
	if res.Changed() {
		p.cfg.Log.InfoContext(ctx, "retention",
			"created", res.Created, "dropped", res.Dropped,
			"poll_runs_deleted", res.PollRunsDeleted, "aircraft_deleted", res.AircraftDeleted,
			"partitions", res.Partitions)
	}
}

// screen keeps the states that may be stored: valid ones (live.State.Valid)
// that the filter keeps. It counts the privacy drops by reason and
// returns how many were invalid. The snapshot is copied, not changed in
// place: the source may still own its slice.
func (p *Poller) screen(ctx context.Context, src string, snap live.Snapshot) (live.Snapshot, int) {
	kept := make([]live.State, 0, len(snap.States))
	invalid := 0
	var dropped map[string]int
	for _, s := range snap.States {
		if !s.Valid() {
			invalid++
			continue
		}
		if p.cfg.Filter != nil {
			if ok, reason := p.cfg.Filter.Keep(s); !ok {
				if dropped == nil {
					dropped = map[string]int{}
				}
				dropped[reason]++
				continue
			}
		}
		kept = append(kept, s)
	}
	for reason, n := range dropped {
		p.cfg.Metrics.privacyDrop(src, reason, n)
	}
	if len(dropped) > 0 {
		// Counts only: the addresses themselves are never logged.
		p.cfg.Log.DebugContext(ctx, "privacy filter", "dropped", dropped)
	}
	snap.States = kept
	return snap, invalid
}

// record passes snap to the recorder, if any. A failure is logged and
// counted; the poll goes on.
func (p *Poller) record(ctx context.Context, snap live.Snapshot) {
	if p.cfg.Recorder == nil {
		return
	}
	err := p.cfg.Recorder.Record(ctx, snap)
	p.cfg.Metrics.recorded(err == nil)
	if err != nil {
		p.cfg.Log.WarnContext(ctx, "recording failed", "err", err)
	}
}

// Poll runs one poll: fetch, write (or record the failure), and choose
// the next delay. It is exported for tests; Run calls it in its loop.
func (p *Poller) Poll(ctx context.Context) Report {
	src := p.cfg.Source.Name()
	clk := p.cfg.Clock
	started := clk.Now()
	wallStart := time.Now()

	fctx, cancel := context.WithTimeout(ctx, p.cfg.FetchTimeout)
	snap, err := p.cfg.Source.Fetch(fctx, p.cfg.BBox)
	cancel()
	finished := clk.Now()
	if ctx.Err() != nil {
		return Report{Err: ctx.Err()} // shutting down: record nothing
	}

	var r Report
	if err == nil {
		var invalid int
		snap, invalid = p.screen(ctx, src, snap)
		p.record(ctx, snap)
		var w writeResult
		w, err = writeSnapshot(ctx, p.db, src, started, finished, snap)
		w.invalid += invalid
		if ctx.Err() != nil {
			return Report{Err: ctx.Err()}
		}
		if err == nil {
			r = Report{Status: StatusOK, PollRunID: w.pollRunID, Positions: w.positions, Aircraft: w.aircraft}
			p.cfg.Metrics.written("positions", w.positions)
			p.cfg.Metrics.written("aircraft", w.aircraft)
			p.cfg.Metrics.drop(DropInvalid, w.invalid)
			p.cfg.Metrics.drop(DropNoPartition, w.noPart)
			p.cfg.Metrics.success(src, int(w.positions), finished, snap.CreditsRemaining)
			if w.invalid+w.noPart > 0 {
				p.cfg.Log.WarnContext(ctx, "states dropped", "invalid", w.invalid, "no_partition", w.noPart)
			}
		} else {
			err = fmt.Errorf("write: %w", err)
		}
	}
	if err != nil {
		r = Report{Status: StatusError, Err: err}
		if errors.Is(err, live.ErrRateLimited) {
			r.Status = StatusRateLimited
		}
		if werr := writeFailure(ctx, p.db, src, r.Status, started, finished, err); werr != nil {
			p.cfg.Log.ErrorContext(ctx, "recording the failed poll failed", "err", werr)
		}
		p.cfg.Log.WarnContext(ctx, "poll failed", "status", r.Status, "err", err)
	}
	p.cfg.Metrics.poll(src, r.Status, time.Since(wallStart))

	var credits *int
	if r.Status == StatusOK {
		credits = snap.CreditsRemaining
	}
	var perr error
	if r.Status != StatusOK {
		perr = r.Err
	}
	r.Delay = p.pacer.next(clk.Now(), perr, credits)
	p.cfg.Metrics.delay(r.Delay)
	p.cfg.Log.DebugContext(ctx, "poll", "status", r.Status, "positions", r.Positions, "next_delay", r.Delay.String())
	return r
}

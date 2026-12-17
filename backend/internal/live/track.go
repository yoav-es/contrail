package live

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Limits from docs/specs/live-ui.md §1, §4 and §5.
const (
	// PictureMaxAge is the oldest report the stream's picture holds: the
	// largest max_age_s a client may ask for.
	PictureMaxAge = 900 * time.Second
	// PictureLimit caps the picture; the freshest reports are kept.
	PictureLimit = 10000
	// TrackMaxPoints caps a track; longer ones are thinned.
	TrackMaxPoints = 5000
	// HistoryLimit caps /live/history; the newest polls are kept.
	HistoryLimit = 2000
)

// Recent returns every aircraft seen within maxAge, at most limit of them
// (the freshest), sorted by icao24 then source. AsOf is the service's now
// and age_s is relative to it.
func (s *Service) Recent(ctx context.Context, maxAge time.Duration, limit int) (model.LiveAircraftList, error) {
	now := s.clock.Now()
	rows, err := s.db.ListRecentAircraft(ctx, store.ListRecentAircraftParams{
		Since:    pgtype.Timestamptz{Time: now.Add(-maxAge), Valid: true},
		RowLimit: int32(limit + 1), // one extra row tells us about truncation
	})
	if err != nil {
		return model.LiveAircraftList{}, fmt.Errorf("recent aircraft: %w", err)
	}
	out := model.LiveAircraftList{AsOf: now.UTC(), Items: make([]model.LiveAircraft, 0, min(len(rows), limit))}
	if len(rows) > limit {
		out.Truncated = true
		rows = rows[:limit]
	}
	for _, r := range rows {
		out.Items = append(out.Items, toLiveAircraft(store.ListLiveAircraftExactRow(r), now))
	}
	// The query orders by last_seen so that LIMIT keeps the freshest; the
	// response is ordered like /live/aircraft. slices.SortFunc with
	// cmp.Or compares by the first key that differs.
	slices.SortFunc(out.Items, func(a, b model.LiveAircraft) int {
		return cmp.Or(cmp.Compare(a.ICAO24, b.ICAO24), cmp.Compare(a.Source, b.Source))
	})
	return out, nil
}

// LatestOkPoll returns the id and source of the latest successful poll,
// both nil before the first one.
func (s *Service) LatestOkPoll(ctx context.Context) (id *int64, source *string, err error) {
	p, err := s.db.GetLatestOkPoll(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, nil, nil
	case err != nil:
		return nil, nil, fmt.Errorf("latest ok poll: %w", err)
	}
	return &p.ID, &p.Source, nil
}

// Track returns one aircraft's positions since now-since, oldest first
// (spec §4). icao24 must already be validated and lowercase. No points in
// the window is model.ErrNotFound.
func (s *Service) Track(ctx context.Context, icao24 string, since time.Duration) (model.LiveTrack, error) {
	from := pgtype.Timestamptz{Time: s.clock.Now().Add(-since), Valid: true}
	out := model.LiveTrack{ICAO24: icao24}

	// The source: the aircraft's current-state row, else its newest
	// position in the window.
	latest, err := s.db.GetLatestAircraftRow(ctx, icao24)
	switch {
	case err == nil:
		out.Source = latest.Source
		out.Callsign = nonEmpty(latest.Callsign)
	case errors.Is(err, pgx.ErrNoRows):
		src, err := s.db.GetLatestPositionSource(ctx, store.GetLatestPositionSourceParams{Icao24: icao24, Since: from})
		if errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("aircraft %q has no positions in the window: %w", icao24, model.ErrNotFound)
		}
		if err != nil {
			return out, fmt.Errorf("track source: %w", err)
		}
		out.Source = src
	default:
		return out, fmt.Errorf("track aircraft: %w", err)
	}

	rows, err := s.db.ListTrackPoints(ctx, store.ListTrackPointsParams{Source: out.Source, Icao24: icao24, Since: from})
	if err != nil {
		return out, fmt.Errorf("track points: %w", err)
	}
	if len(rows) == 0 {
		return out, fmt.Errorf("aircraft %q has no positions in the window: %w", icao24, model.ErrNotFound)
	}
	keep := thin(len(rows), TrackMaxPoints)
	out.Truncated = len(keep) < len(rows)
	out.Points = make([]model.TrackPoint, 0, len(keep))
	for _, i := range keep {
		r := rows[i]
		out.Points = append(out.Points, model.TrackPoint{
			At:         r.ObservedAt.Time.UTC(),
			Location:   model.Location{Lat: model.Coord(r.Lat), Lon: model.Coord(r.Lon)},
			AltitudeM:  round1(r.BaroAltitudeM),
			VelocityMS: round1(r.VelocityMs),
			HeadingDeg: heading1(r.HeadingDeg),
			OnGround:   r.OnGround,
		})
	}
	return out, nil
}

// thin returns the indexes of the n rows to keep: all of them up to limit,
// else rows 0, k, 2k, ... with k = ceil(n/limit), plus always the last
// row (so the result can be limit+1 long, e.g. n = 2*limit).
func thin(n, limit int) []int {
	if n <= limit {
		idx := make([]int, n)
		for i := range idx {
			idx[i] = i
		}
		return idx
	}
	k := (n + limit - 1) / limit
	idx := make([]int, 0, limit+1)
	for i := 0; i < n; i += k {
		idx = append(idx, i)
	}
	if idx[len(idx)-1] != n-1 {
		idx = append(idx, n-1)
	}
	return idx
}

// History returns the polls that finished within window, oldest first,
// the newest HistoryLimit of them (spec §5).
func (s *Service) History(ctx context.Context, window time.Duration) (model.LiveHistory, error) {
	rows, err := s.db.ListPollHistory(ctx, store.ListPollHistoryParams{
		Since:    pgtype.Timestamptz{Time: s.clock.Now().Add(-window), Valid: true},
		RowLimit: HistoryLimit,
	})
	if err != nil {
		return model.LiveHistory{}, fmt.Errorf("poll history: %w", err)
	}
	out := model.LiveHistory{WindowS: int64(window / time.Second), Items: make([]model.PollHistory, 0, len(rows))}
	for _, r := range rows {
		out.Items = append(out.Items, model.PollHistory{
			At:       r.FinishedAt.Time.UTC(),
			Source:   r.Source,
			Status:   r.Status,
			Aircraft: int64(r.AircraftCount),
		})
	}
	return out, nil
}

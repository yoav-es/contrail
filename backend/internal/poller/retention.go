package poller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Partitions and retention (spec §4).
//
// positions is a partitioned table: one parent with no rows of its own and
// one child table ("partition") per UTC day, positions_YYYYMMDD. PostgreSQL
// routes each inserted row to the partition whose range covers its
// observed_at, and fails the INSERT if none does, so partitions must exist
// before data for their day arrives. Dropping a whole day is a quick
// catalogue change, where DELETE would rewrite millions of rows and leave
// dead tuples for VACUUM.

// DB is what the poller needs from the database: *pgxpool.Pool and pgx.Tx
// both satisfy it.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

const partitionPrefix = "positions_"

// PartitionName is the partition for the UTC day of t.
func PartitionName(t time.Time) string {
	return partitionPrefix + t.UTC().Format("20060102")
}

// partitionDay parses a partition name back to its day; ok=false for a
// table that doesn't follow the naming scheme.
func partitionDay(name string) (time.Time, bool) {
	s, ok := strings.CutPrefix(name, partitionPrefix)
	if !ok {
		return time.Time{}, false
	}
	d, err := time.ParseInLocation("20060102", s, time.UTC)
	return d, err == nil
}

func dayOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// listPartitions returns the partitions of positions, oldest first.
// pg_inherits links each partition to its parent table.
func listPartitions(ctx context.Context, db DB) ([]string, error) {
	rows, err := db.Query(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'positions'::regclass
		ORDER BY c.relname`)
	if err != nil {
		return nil, fmt.Errorf("list partitions: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list partitions: %w", err)
	}
	return names, nil
}

// RetentionResult says what one retention run changed.
type RetentionResult struct {
	Created, Dropped []string
	PollRunsDeleted  int64
	AircraftDeleted  int64
	Partitions       int // partitions left
}

// Changed reports whether the run did anything.
func (r RetentionResult) Changed() bool {
	return len(r.Created) > 0 || len(r.Dropped) > 0 || r.PollRunsDeleted > 0 || r.AircraftDeleted > 0
}

// RunRetention makes sure the partitions for today and tomorrow (UTC)
// exist, drops partitions whose upper bound is older than now-keep, and
// deletes poll_runs and aircraft rows older than now-keep. It is
// idempotent: a second run with the same now changes nothing.
func RunRetention(ctx context.Context, db DB, now time.Time, keep time.Duration) (RetentionResult, error) {
	var res RetentionResult
	names, err := listPartitions(ctx, db)
	if err != nil {
		return res, err
	}
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}

	today := dayOf(now)
	for _, day := range []time.Time{today, today.AddDate(0, 0, 1)} {
		name := PartitionName(day)
		if have[name] {
			continue
		}
		// DDL can't take bind parameters, so the statement is built as a
		// string. The name comes from a date format and the bounds from
		// time.Format, never from user input; pgx.Identifier quotes the
		// name anyway. The range is [day 00:00, next day 00:00) in UTC.
		sql := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF positions FOR VALUES FROM ('%s') TO ('%s')`,
			pgx.Identifier{name}.Sanitize(),
			day.Format("2006-01-02 15:04:05+00"), day.AddDate(0, 0, 1).Format("2006-01-02 15:04:05+00"))
		if _, err := db.Exec(ctx, sql); err != nil {
			return res, fmt.Errorf("create partition %s: %w", name, err)
		}
		res.Created = append(res.Created, name)
		have[name] = true
	}

	cutoff := now.Add(-keep)
	for _, name := range names {
		day, ok := partitionDay(name)
		if !ok || !day.AddDate(0, 0, 1).Before(cutoff) {
			continue // keep: its upper bound is within retention
		}
		if _, err := db.Exec(ctx, "DROP TABLE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
			return res, fmt.Errorf("drop partition %s: %w", name, err)
		}
		res.Dropped = append(res.Dropped, name)
		delete(have, name)
	}
	res.Partitions = len(have)

	tag, err := db.Exec(ctx, "DELETE FROM poll_runs WHERE started_at < $1", cutoff)
	if err != nil {
		return res, fmt.Errorf("delete old poll_runs: %w", err)
	}
	res.PollRunsDeleted = tag.RowsAffected()
	tag, err = db.Exec(ctx, "DELETE FROM aircraft WHERE last_seen < $1", cutoff)
	if err != nil {
		return res, fmt.Errorf("delete old aircraft: %w", err)
	}
	res.AircraftDeleted = tag.RowsAffected()
	return res, nil
}

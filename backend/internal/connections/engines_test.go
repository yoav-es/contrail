package connections

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/store"
	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// TestEnginesAgree runs both engines on every ordered airport pair of the
// fixture, with every max_stops, several detour caps and both
// same_airline values, and requires identical results.
func TestEnginesAgree(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	ctx := context.Background()
	q := store.New(pool)

	g, err := BuildGraph(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	engines := []Engine{NewMemoryEngine(func() *Graph { return g }), NewSQLEngine(q)}

	var ids []int64
	if err := pgxQuery(ctx, pool, "SELECT id FROM airports ORDER BY id", &ids); err != nil {
		t.Fatal(err)
	}

	nonEmpty := 0
	for _, from := range ids {
		for _, to := range ids {
			if from == to {
				continue
			}
			direct, err := q.GetAirportDistanceKm(ctx, store.GetAirportDistanceKmParams{FromID: from, ToID: to})
			if err != nil {
				t.Fatal(err)
			}
			for legs := 1; legs <= 3; legs++ {
				for _, detour := range []float64{1, 1.5, 3} {
					for _, same := range []bool{false, true} {
						for _, limit := range []int{50, 2} {
							query := Query{FromID: from, ToID: to, MaxLegs: legs,
								Cap: detour * direct * (1 + capEpsilon), SameAirline: same, Limit: limit}
							name := fmt.Sprintf("%d->%d legs=%d detour=%g same=%v limit=%d", from, to, legs, detour, same, limit)
							mem, err := engines[0].Search(ctx, query)
							if err != nil {
								t.Fatalf("%s memory: %v", name, err)
							}
							sql, err := engines[1].Search(ctx, query)
							if err != nil {
								t.Fatalf("%s sql: %v", name, err)
							}
							if !reflect.DeepEqual(mem, sql) {
								t.Errorf("%s: engines differ\nmemory: %s\nsql:    %s", name, describe(mem), describe(sql))
							}
							if !slices.IsSortedFunc(mem, comparePaths) {
								t.Errorf("%s: not in spec order: %s", name, describe(mem))
							}
							if len(mem) > 0 {
								nonEmpty++
							}
						}
					}
				}
			}
		}
	}
	if nonEmpty == 0 {
		t.Fatal("every search was empty; the comparison proves nothing")
	}
}

func describe(ps []Path) string {
	out := ""
	for _, p := range ps {
		out += fmt.Sprintf("%v %.3f; ", idents(p), p.TotalKm)
	}
	return out
}

func pgxQuery(ctx context.Context, pool *pgxpool.Pool, sql string, ids *[]int64) error {
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		*ids = append(*ids, id)
	}
	return rows.Err()
}

// BenchmarkEngines compares the engines on the real dataset. It needs a
// database with the full import:
//
//	CONTRAIL_BENCH_DSN=postgres://user:pass@127.0.0.1:5432/contrail?sslmode=disable \
//	  go test ./internal/connections -run '^$' -bench Engines -benchmem
func BenchmarkEngines(b *testing.B) {
	dsn := os.Getenv("CONTRAIL_BENCH_DSN")
	if dsn == "" {
		b.Skip("set CONTRAIL_BENCH_DSN to a database with the full dataset")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	q := store.New(pool)

	g, err := BuildGraph(ctx, q)
	if err != nil {
		b.Fatal(err)
	}
	engines := []Engine{NewMemoryEngine(func() *Graph { return g }), NewSQLEngine(q)}

	pairs := []struct{ from, to string }{
		{"LHR", "SYD"}, {"JFK", "BKK"}, {"TLV", "JFK"},
		{"LLHZ", "JFK"}, // Herzliya has no routes: no path
	}
	for _, pair := range pairs {
		from, err := q.FindAirportByCode(ctx, pair.from)
		if err != nil {
			b.Fatalf("%s: %v", pair.from, err)
		}
		to, err := q.FindAirportByCode(ctx, pair.to)
		if err != nil {
			b.Fatalf("%s: %v", pair.to, err)
		}
		direct, err := q.GetAirportDistanceKm(ctx, store.GetAirportDistanceKmParams{FromID: from.ID, ToID: to.ID})
		if err != nil {
			b.Fatal(err)
		}
		for _, stops := range []int{1, 2} {
			query := Query{FromID: from.ID, ToID: to.ID, MaxLegs: stops + 1,
				Cap: 1.5 * direct * (1 + capEpsilon), Limit: 20}
			// Same answers on the real data, too, before timing anything.
			mem, err1 := engines[0].Search(ctx, query)
			sql, err2 := engines[1].Search(ctx, query)
			if err1 != nil || err2 != nil || !reflect.DeepEqual(mem, sql) {
				b.Fatalf("%s-%s stops=%d: engines differ (%v, %v)\nmemory: %s\nsql:    %s",
					pair.from, pair.to, stops, err1, err2, describe(mem), describe(sql))
			}
			for _, e := range engines {
				b.Run(fmt.Sprintf("%s-%s/stops=%d/%s", pair.from, pair.to, stops, e.Name()), func(b *testing.B) {
					var n int
					for b.Loop() {
						ps, err := e.Search(ctx, query)
						if err != nil {
							b.Fatal(err)
						}
						n = len(ps)
					}
					b.ReportMetric(float64(n), "paths")
				})
			}
		}
	}
}

// BenchmarkBuildGraph measures loading the whole graph (part of every
// snapshot rebuild with the memory engine).
func BenchmarkBuildGraph(b *testing.B) {
	dsn := os.Getenv("CONTRAIL_BENCH_DSN")
	if dsn == "" {
		b.Skip("set CONTRAIL_BENCH_DSN to a database with the full dataset")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	q := store.New(pool)
	for b.Loop() {
		if _, err := BuildGraph(ctx, q); err != nil {
			b.Fatal(err)
		}
	}
}

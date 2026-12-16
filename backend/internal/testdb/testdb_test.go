package testdb_test

import (
	"context"
	"testing"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// The fixture is a contract: other packages' tests depend on these numbers.
// If you change the fixture, update this test and the module docs.
func TestStaticSmallFixture(t *testing.T) {
	pool := testdb.Start(t, testdb.WithFixture("static_small"))
	ctx := context.Background()

	counts := map[string]int{
		"countries":      7,
		"airports":       10,
		"airlines":       6,
		"aircraft_types": 5,
		"routes":         28,
	}
	for table, want := range counts {
		var got int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&got); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if got != want {
			t.Errorf("%s: %d rows, want %d", table, got, want)
		}
	}

	// TLV-LHR great-circle distance is about 3,590 km.
	var km float64
	err := pool.QueryRow(ctx, `
		SELECT r.distance_km FROM routes r
		JOIN airports s ON s.id = r.src_airport_id
		JOIN airports d ON d.id = r.dst_airport_id
		WHERE r.airline_id = 1 AND s.iata = 'TLV' AND d.iata = 'LHR'`).Scan(&km)
	if err != nil {
		t.Fatal(err)
	}
	if km < 3500 || km > 3700 {
		t.Errorf("TLV-LHR distance = %.0f km, want about 3590", km)
	}
}

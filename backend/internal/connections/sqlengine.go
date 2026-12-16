package connections

import (
	"context"

	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// SearchStore is what SQLEngine needs.
type SearchStore interface {
	SearchConnections(ctx context.Context, arg store.SearchConnectionsParams) ([]store.SearchConnectionsRow, error)
}

// SQLEngine runs one query per search (SearchConnections in
// internal/store/queries/connections.sql): explicit joins for 1, 2 and 3
// legs, sorted and limited in the database.
type SQLEngine struct{ db SearchStore }

// NewSQLEngine returns an engine querying db.
func NewSQLEngine(db SearchStore) *SQLEngine { return &SQLEngine{db: db} }

// Name implements Engine.
func (*SQLEngine) Name() string { return "sql" }

// Search implements Engine.
func (e *SQLEngine) Search(ctx context.Context, q Query) ([]Path, error) {
	rows, err := e.db.SearchConnections(ctx, store.SearchConnectionsParams{
		FromID:      q.FromID,
		ToID:        q.ToID,
		Cap:         q.Cap,
		MaxLegs:     int32(q.MaxLegs),
		SameAirline: q.SameAirline,
		RowLimit:    int32(q.Limit),
	})
	if err != nil {
		return nil, err
	}

	// One row per (itinerary, leg, airline), ordered by rank, leg, airline:
	// a new rank starts a path, a new leg number starts a leg.
	paths := []Path{}
	var rank int64
	for _, r := range rows {
		if len(paths) == 0 || r.Rank != rank {
			rank = r.Rank
			paths = append(paths, Path{TotalKm: r.TotalKm})
		}
		p := &paths[len(paths)-1]
		if len(p.Legs) < int(r.LegNo) {
			p.Legs = append(p.Legs, PathLeg{
				Src: model.SummaryFields{
					Ident: r.SrcIdent, IATA: r.SrcIata, Name: r.SrcName, Type: r.SrcType,
					Municipality: r.SrcMunicipality, CountryCode: r.SrcCountryCode, Lat: r.SrcLat, Lon: r.SrcLon,
				}.Summary(),
				Dst: model.SummaryFields{
					Ident: r.DstIdent, IATA: r.DstIata, Name: r.DstName, Type: r.DstType,
					Municipality: r.DstMunicipality, CountryCode: r.DstCountryCode, Lat: r.DstLat, Lon: r.DstLon,
				}.Summary(),
				Km: r.LegKm,
			})
		}
		l := &p.Legs[len(p.Legs)-1]
		l.Airlines = append(l.Airlines, model.LegAirline{
			ID: r.AirlineID, Name: r.AirlineName, IATA: model.Text(r.AirlineIata),
			Codeshare: r.Codeshare, Stops: r.Stops,
		})
	}
	return paths, nil
}

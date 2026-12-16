package model

import "time"

// LiveStatus is the response of /live/status.
type LiveStatus struct {
	State            string     `json:"state"` // live | delayed | down | no_data
	Source           *string    `json:"source"`
	Simulated        bool       `json:"simulated"`
	LastPollAt       *time.Time `json:"last_poll_at"`
	LastSuccessAt    *time.Time `json:"last_success_at"`
	StalenessS       *int64     `json:"staleness_s"`
	Aircraft         int64      `json:"aircraft"`
	PollsLastHour    int64      `json:"polls_last_hour"`
	FailuresLastHour int64      `json:"failures_last_hour"`
}

// LiveAircraftList is the response of /live/aircraft.
type LiveAircraftList struct {
	AsOf      time.Time      `json:"as_of"`
	Truncated bool           `json:"truncated"`
	Items     []LiveAircraft `json:"items"`
}

// LiveAircraft is the latest report of one aircraft.
type LiveAircraft struct {
	ICAO24         string    `json:"icao24"`
	Source         string    `json:"source"`
	Callsign       *string   `json:"callsign"`
	OriginCountry  *string   `json:"origin_country"`
	Location       Location  `json:"location"`
	AltitudeM      *float64  `json:"altitude_m"`
	VelocityMS     *float64  `json:"velocity_ms"`
	HeadingDeg     *float64  `json:"heading_deg"`
	VerticalRateMS *float64  `json:"vertical_rate_ms"`
	OnGround       bool      `json:"on_ground"`
	LastSeen       time.Time `json:"last_seen"`
	AgeS           int64     `json:"age_s"`
}

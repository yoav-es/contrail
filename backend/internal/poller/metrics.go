package poller

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics are the poller's Prometheus metrics (spec §6), in a private
// registry like internal/metrics. All methods are safe on a nil *Metrics,
// which records nothing.
type Metrics struct {
	reg         *prometheus.Registry
	polls       *prometheus.CounterVec
	duration    *prometheus.HistogramVec
	aircraft    *prometheus.GaugeVec
	lastSuccess *prometheus.GaugeVec
	nextDelay   prometheus.Gauge
	credits     *prometheus.GaugeVec
	rows        *prometheus.CounterVec
	dropped     *prometheus.CounterVec
	partitions  prometheus.Gauge
	lockHeld    prometheus.Gauge
}

// Drop reasons for contrail_poller_states_dropped_total.
const (
	DropInvalid     = "invalid"
	DropNoPartition = "no_partition"
)

// NewMetrics creates the metrics, plus the Go runtime and process
// collectors. source labels the per-source series created up front.
func NewMetrics(source string) *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		polls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_poller_polls_total",
			Help: "Polls by source and outcome (ok, rate_limited, error).",
		}, []string{"source", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "contrail_poller_poll_duration_seconds",
			Help:    "Time for one poll: fetch plus write.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30},
		}, []string{"source"}),
		aircraft: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "contrail_poller_aircraft",
			Help: "Aircraft in the last successful poll.",
		}, []string{"source"}),
		lastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "contrail_poller_last_success_timestamp_seconds",
			Help: "Unix time of the last successful poll.",
		}, []string{"source"}),
		nextDelay: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "contrail_poller_next_delay_seconds",
			Help: "The delay pacing chose last.",
		}),
		credits: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "contrail_poller_credits_remaining",
			Help: "API credits left, when the source reports them.",
		}, []string{"source"}),
		rows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_poller_rows_written_total",
			Help: "Rows written, by table (positions, aircraft).",
		}, []string{"table"}),
		dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "contrail_poller_states_dropped_total",
			Help: "States not stored, by reason (invalid, no_partition).",
		}, []string{"reason"}),
		partitions: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "contrail_poller_partitions",
			Help: "Existing positions partitions.",
		}),
		lockHeld: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "contrail_poller_lock_held",
			Help: "1 while this process holds the poller advisory lock.",
		}),
	}
	m.reg.MustRegister(
		m.polls, m.duration, m.aircraft, m.lastSuccess, m.nextDelay, m.credits,
		m.rows, m.dropped, m.partitions, m.lockHeld,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	// Series that start at 0, so dashboards show "0" rather than "no data".
	// credits_remaining is deliberately not touched: it only exists for
	// sources that report credits.
	for _, s := range []string{StatusOK, StatusRateLimited, StatusError} {
		m.polls.WithLabelValues(source, s)
	}
	m.rows.WithLabelValues("positions")
	m.rows.WithLabelValues("aircraft")
	m.dropped.WithLabelValues(DropInvalid)
	m.dropped.WithLabelValues(DropNoPartition)
	return m
}

// Handler serves the registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{Registry: m.reg})
}

// Registry exposes the registry, for tests.
func (m *Metrics) Registry() *prometheus.Registry { return m.reg }

func (m *Metrics) poll(source, status string, d time.Duration) {
	if m == nil {
		return
	}
	m.polls.WithLabelValues(source, status).Inc()
	m.duration.WithLabelValues(source).Observe(d.Seconds())
}

func (m *Metrics) success(source string, aircraft int, at time.Time, credits *int) {
	if m == nil {
		return
	}
	m.aircraft.WithLabelValues(source).Set(float64(aircraft))
	m.lastSuccess.WithLabelValues(source).Set(float64(at.Unix()))
	if credits != nil {
		m.credits.WithLabelValues(source).Set(float64(*credits))
	}
}

func (m *Metrics) delay(d time.Duration) {
	if m != nil {
		m.nextDelay.Set(d.Seconds())
	}
}

func (m *Metrics) written(table string, n int64) {
	if m != nil {
		m.rows.WithLabelValues(table).Add(float64(n))
	}
}

func (m *Metrics) drop(reason string, n int) {
	if m != nil && n > 0 {
		m.dropped.WithLabelValues(reason).Add(float64(n))
	}
}

func (m *Metrics) setPartitions(n int) {
	if m != nil {
		m.partitions.Set(float64(n))
	}
}

func (m *Metrics) setLock(held bool) {
	if m == nil {
		return
	}
	v := 0.0
	if held {
		v = 1
	}
	m.lockHeld.Set(v)
}

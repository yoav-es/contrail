package metrics

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// poolCollector reports pgxpool.Stat() at scrape time. It implements the
// prometheus.Collector interface (Describe + Collect) instead of updating
// gauges in a loop: the values are read only when Prometheus asks.
type poolCollector struct {
	stat func() *pgxpool.Stat

	acquired, idle, total, max     *prometheus.Desc
	acquires, acquireWait, emptyAc *prometheus.Desc
}

func newPoolCollector(stat func() *pgxpool.Stat) *poolCollector {
	d := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc("contrail_db_pool_"+name, help, nil, nil)
	}
	return &poolCollector{
		stat:        stat,
		acquired:    d("acquired_connections", "Connections in use by a request now."),
		idle:        d("idle_connections", "Open connections waiting to be used."),
		total:       d("total_connections", "Open connections (acquired, idle and being opened)."),
		max:         d("max_connections", "The pool's maximum size."),
		acquires:    d("acquires_total", "Connections handed out since start."),
		acquireWait: d("acquire_wait_seconds_total", "Total time spent waiting for a connection."),
		emptyAc:     d("empty_acquires_total", "Acquires that had to wait because no connection was idle."),
	}
}

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.acquired, c.idle, c.total, c.max, c.acquires, c.acquireWait, c.emptyAc} {
		ch <- d
	}
}

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.stat()
	gauge := func(d *prometheus.Desc, v float64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v)
	}
	counter := func(d *prometheus.Desc, v float64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, v)
	}
	gauge(c.acquired, float64(s.AcquiredConns()))
	gauge(c.idle, float64(s.IdleConns()))
	gauge(c.total, float64(s.TotalConns()))
	gauge(c.max, float64(s.MaxConns()))
	counter(c.acquires, float64(s.AcquireCount()))
	counter(c.acquireWait, s.AcquireDuration().Seconds())
	counter(c.emptyAc, float64(s.EmptyAcquireCount()))
}

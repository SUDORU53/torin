package observability

import "github.com/prometheus/client_golang/prometheus"

// NewRegistry builds a fresh Prometheus registry. Callers register
// function-based collectors (see NewCounterFunc) that pull from existing
// atomic counters — no separate metrics-update goroutine is needed since
// internal/events.Engine and internal/automation.Engine already maintain
// their own atomic counters for logging; Prometheus just reads them on
// scrape (plan §29).
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGoCollector())
	reg.MustRegister(prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	return reg
}

// NewCounterFunc wraps an externally-maintained cumulative value (e.g. an
// atomic counter snapshot) as a Prometheus CounterFunc, avoiding a
// duplicate counter that would need independent incrementing.
func NewCounterFunc(name, help string, fn func() float64) prometheus.CounterFunc {
	return prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: name,
		Help: help,
	}, fn)
}

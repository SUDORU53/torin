package observability

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/torin/torin/internal/events"
)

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

// EventEngine is an interface providing engine metrics to decouple observability
// from the events package internals.
type EventEngine interface {
	QueueDepth() int
	Snapshot() events.Stats
}

// RegisterEventEngine adds Event Engine metrics to the given registry.
func RegisterEventEngine(reg *prometheus.Registry, e EventEngine) {
	reg.MustRegister(NewCounterFunc("torin_events_published_total", "Total events published to the engine", func() float64 { return float64(e.Snapshot().Published) }))
	reg.MustRegister(NewCounterFunc("torin_events_processed_total", "Total events processed by handlers", func() float64 { return float64(e.Snapshot().Processed) }))
	reg.MustRegister(NewCounterFunc("torin_events_shed_total", "Total events shed due to backpressure", func() float64 { return float64(e.Snapshot().Shed) }))
	reg.MustRegister(NewCounterFunc("torin_events_duplicate_total", "Total duplicate events ignored", func() float64 { return float64(e.Snapshot().Duplicate) }))
	reg.MustRegister(NewCounterFunc("torin_events_panicked_total", "Total events that caused a handler panic", func() float64 { return float64(e.Snapshot().Panicked) }))
	reg.MustRegister(NewCounterFunc("torin_events_errored_total", "Total events that caused a handler error", func() float64 { return float64(e.Snapshot().Errored) }))
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "torin_events_queue_depth",
		Help: "Current depth of the event queue",
	}, func() float64 { return float64(e.QueueDepth()) }))
}

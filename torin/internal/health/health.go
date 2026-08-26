// Package health implements TORIN's component health registry and the
// liveness/readiness HTTP surface.
//
// Semantics:
//   - /healthz (liveness): 200 while the process is able to serve at all.
//   - /readyz (readiness): aggregated component status; FAIL yields 503,
//     DEGRADED still yields 200 with per-component detail.
//
// Components self-report via registered checkers. The registry performs
// detection first; recovery attempts are the responsibility of the owning
// subsystem (see architecture.md §30).
package health

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Status is the health of a single component.
type Status string

const (
	StatusOK       Status = "ok"
	StatusDegraded Status = "degraded"
	StatusFail     Status = "fail"
)

// CheckTimeout bounds each individual component check.
const CheckTimeout = 2 * time.Second

// Checker reports the current status of a component. Implementations must
// be safe for concurrent calls and must not block beyond CheckTimeout.
type Checker func(ctx context.Context) Status

// Registry holds named component checkers and computes aggregates.
type Registry struct {
	mu    sync.RWMutex
	check map[string]Checker
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{check: make(map[string]Checker)}
}

// Register adds or replaces the checker for a component name.
func (r *Registry) Register(name string, c Checker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.check[name] = c
}

// Unregister removes a component checker.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.check, name)
}

// Snapshot runs all checks concurrently, each bounded by CheckTimeout,
// and returns statuses keyed by component name.
func (r *Registry) Snapshot(ctx context.Context) map[string]Status {
	r.mu.RLock()
	names := make([]string, 0, len(r.check))
	fns := make(map[string]Checker, len(r.check))
	for n, f := range r.check {
		names = append(names, n)
		fns[n] = f
	}
	r.mu.RUnlock()

	out := make(map[string]Status, len(names))
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, n := range names {
		wg.Add(1)
		go func(name string, fn Checker) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
			defer cancel()

			st := StatusFail
			done := make(chan Status, 1)
			go func() { done <- fn(cctx) }()
			select {
			case s := <-done:
				st = s
				if st == "" {
					st = StatusFail
				}
			case <-cctx.Done():
				// timeout or parent cancellation: report fail
			}

			mu.Lock()
			out[name] = st
			mu.Unlock()
		}(n, fns[n])
	}
	wg.Wait()
	return out
}

// Overall reduces component statuses to one: Fail > Degraded > Ok.
func Overall(ss map[string]Status) Status {
	worst := StatusOK
	for _, s := range ss {
		switch s {
		case StatusFail:
			return StatusFail
		case StatusDegraded:
			worst = StatusDegraded
		}
	}
	return worst
}

// Server serves liveness/readiness endpoints on an internal listener.
type Server struct {
	srv *http.Server
	reg *Registry
	log *slog.Logger
}

// NewServer builds the health server bound to addr. metrics may be nil to
// skip exposing /metrics (e.g. in tests that don't need it).
func NewServer(addr string, reg *Registry, log *slog.Logger, pprofEnabled bool, metrics *prometheus.Registry) *Server {
	mux := http.NewServeMux()
	s := &Server{
		reg: reg,
		log: log,
		srv: &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		},
	}

	mux.HandleFunc("GET /healthz", s.handleLiveness)
	mux.HandleFunc("GET /readyz", s.handleReadiness)
	if metrics != nil {
		mux.Handle("GET /metrics", promhttp.HandlerFor(metrics, promhttp.HandlerOpts{}))
	}
	if pprofEnabled {
		// Real net/http/pprof wiring (performance.md §5). Gated by config
		// (cfg.PprofEnabled) and separately forbidden in production by
		// config.Validate — this listener is internal-only and must never
		// be published externally.
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	return s
}

func (s *Server) handleLiveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": string(StatusOK)})
}

func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	snap := s.reg.Snapshot(r.Context())
	overall := Overall(snap)

	body := struct {
		Status     string            `json:"status"`
		Components map[string]Status `json:"components"`
	}{Status: string(overall), Components: snap}

	code := http.StatusOK
	if overall == StatusFail {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, body)
}

// Run starts the listener and blocks until ctx is cancelled or the server
// fails; on ctx cancellation it shuts down gracefully within ShutdownTimeout.
const ShutdownTimeout = 10 * time.Second

func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		if err := s.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- fmt.Errorf("health server: %w", err)
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
		defer cancel()
		if err := s.srv.Shutdown(shCtx); err != nil {
			s.log.Warn("health server shutdown incomplete", slog.String("error", err.Error()))
		}
		return nil
	case err := <-errCh:
		return err
	}
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	_ = enc.Encode(body)
}

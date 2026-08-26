package health

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestOverallWorstWins(t *testing.T) {
	cases := []struct {
		name string
		in   map[string]Status
		want Status
	}{
		{"all ok", map[string]Status{"a": StatusOK}, StatusOK},
		{"degraded", map[string]Status{"a": StatusOK, "b": StatusDegraded}, StatusDegraded},
		{"fail dominates", map[string]Status{"a": StatusOK, "b": StatusDegraded, "c": StatusFail}, StatusFail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Overall(tc.in); got != tc.want {
				t.Errorf("Overall() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSnapshotRunsChecks(t *testing.T) {
	reg := NewRegistry()
	reg.Register("pg", func(context.Context) Status { return StatusOK })
	reg.Register("valkey", func(context.Context) Status { return StatusDegraded })

	snap := reg.Snapshot(context.Background())
	if snap["pg"] != StatusOK || snap["valkey"] != StatusDegraded {
		t.Fatalf("Snapshot() = %v", snap)
	}
}

func TestSnapshotCheckTimeoutYieldsFail(t *testing.T) {
	reg := NewRegistry()
	start := time.Now()
	reg.Register("slow", func(ctx context.Context) Status {
		<-ctx.Done() // ignore deadline: simulates a stuck check
		return StatusOK
	})

	snap := reg.Snapshot(context.Background())
	if snap["slow"] != StatusFail {
		t.Fatalf("status = %q, want %q on timeout", snap["slow"], StatusFail)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("check not bounded by CheckTimeout: %s", elapsed)
	}
}

func TestUnregister(t *testing.T) {
	reg := NewRegistry()
	reg.Register("x", func(context.Context) Status { return StatusOK })
	reg.Unregister("x")

	if snap := reg.Snapshot(context.Background()); len(snap) != 0 {
		t.Fatalf("Snapshot() after Unregister = %v, want empty", snap)
	}
}

func TestReadinessEndpoint(t *testing.T) {
	reg := NewRegistry()

	var failing atomic.Bool
	reg.Register("db", func(context.Context) Status {
		if failing.Load() {
			return StatusFail
		}
		return StatusOK
	})
	reg.Register("cache", func(context.Context) Status { return StatusOK })

	srv := NewServer(":0", reg, discardLogger(), false, nil)

	t.Run("200 when all ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		srv.handleReadiness(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assertJSONStatus(t, rec, http.StatusOK, StatusOK)
	})

	t.Run("503 when component fails", func(t *testing.T) {
		failing.Store(true)
		rec := httptest.NewRecorder()
		srv.handleReadiness(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assertJSONStatus(t, rec, http.StatusServiceUnavailable, StatusFail)
	})
}

func TestLivenessEndpoint(t *testing.T) {
	srv := NewServer(":0", NewRegistry(), discardLogger(), false, nil)
	rec := httptest.NewRecorder()
	srv.handleLiveness(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assertJSONStatus(t, rec, http.StatusOK, StatusOK)
}

func TestMetricsEndpointServesRegistry(t *testing.T) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewCounter(prometheus.CounterOpts{
		Name: "torin_test_probe_total", Help: "probe",
	}))

	srv := NewServer(":0", NewRegistry(), discardLogger(), false, reg)
	ts := httptest.NewServer(srv.srv.Handler)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics error = %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if !contains(string(body), "torin_test_probe_total") {
		t.Fatalf("/metrics missing registered family; body head=%s", string(body)[:min(len(body), 200)])
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func assertJSONStatus(t *testing.T, rec *httptest.ResponseRecorder, wantCode int, wantStatus Status) {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("code = %d, want %d; body=%s", rec.Code, wantCode, rec.Body.String())
	}
	var body struct {
		Status     string            `json:"status"`
		Components map[string]Status `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not valid JSON: %v", err)
	}
	if body.Status != string(wantStatus) {
		t.Fatalf("aggregate status = %q, want %q", body.Status, wantStatus)
	}
}

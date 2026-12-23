package containers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInventoryMetricsAndUnknownSamples(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/missing/stats" {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":300},"system_cpu_usage":2000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":200},"system_cpu_usage":1000},"memory_stats":{"usage":1000,"limit":4000,"stats":{"inactive_file":200}}}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}}
	rows := []Container{{ID: "app", State: "running"}, {ID: "missing", State: "running"}, {ID: "stopped", State: "exited"}}
	m.inventoryMetrics(context.Background(), rows)
	if rows[0].Metrics == nil || rows[0].Metrics.CPU == nil || *rows[0].Metrics.CPU != 20 || rows[0].Metrics.Memory != 800 {
		t.Fatal(rows[0].Metrics)
	}
	if rows[1].Metrics != nil || rows[2].Metrics != nil {
		t.Fatal("unknown samples fabricated")
	}
}

package bridge

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbe(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected metrics request")
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	addr := s.Listener.Addr().String()
	if err := Probe(addr, "healthz"); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"readyz", "metrics", "../healthz"} {
		if Probe(addr, endpoint) == nil {
			t.Errorf("unexpected success for %q", endpoint)
		}
	}
	if Probe("localhost:9091", "healthz") == nil {
		t.Fatal("expected a literal loopback address")
	}
	redirect := httptest.NewServer(http.RedirectHandler(s.URL+"/healthz", http.StatusFound))
	defer redirect.Close()
	if Probe(redirect.Listener.Addr().String(), "readyz") == nil {
		t.Fatal("followed a probe redirect")
	}
}

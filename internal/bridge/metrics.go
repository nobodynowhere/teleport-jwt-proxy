package bridge

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"net/http"
)

type metrics struct {
	reg            *prometheus.Registry
	requests       *prometheus.CounterVec
	duration       *prometheus.HistogramVec
	authSuccess    prometheus.Counter
	authFailure    *prometheus.CounterVec
	jwksRefresh    prometheus.Counter
	jwksErrors     prometheus.Counter
	jwksLast       prometheus.Gauge
	upstreamErrors prometheus.Counter
}

func newMetrics(version string) *metrics {
	r := prometheus.NewRegistry()
	counter := func(name, help string) prometheus.Counter {
		c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
		r.MustRegister(c)
		return c
	}
	m := &metrics{reg: r,
		requests:       prometheus.NewCounterVec(prometheus.CounterOpts{Name: "jwt_proxy_requests_total", Help: "Requests by listener and outcome."}, []string{"listener", "status_class"}),
		duration:       prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "jwt_proxy_request_duration_seconds", Help: "Request duration by listener.", Buckets: prometheus.DefBuckets}, []string{"listener"}),
		authSuccess:    counter("jwt_proxy_authentication_success_total", "Validated application JWTs."),
		authFailure:    prometheus.NewCounterVec(prometheus.CounterOpts{Name: "jwt_proxy_authentication_failure_total", Help: "Authentication failures by bounded reason."}, []string{"reason"}),
		jwksRefresh:    counter("jwt_proxy_jwks_refresh_total", "JWKS refresh attempts."),
		jwksErrors:     counter("jwt_proxy_jwks_refresh_errors_total", "Failed JWKS refreshes."),
		jwksLast:       prometheus.NewGauge(prometheus.GaugeOpts{Name: "jwt_proxy_jwks_last_success_timestamp_seconds", Help: "Last successful JWKS refresh in Unix seconds."}),
		upstreamErrors: counter("jwt_proxy_upstream_errors_total", "Reverse proxy upstream errors.")}
	r.MustRegister(m.requests, m.duration, m.authFailure, m.jwksLast)
	build := prometheus.NewGauge(prometheus.GaugeOpts{Name: "jwt_proxy_build_info", Help: "Build metadata.", ConstLabels: prometheus.Labels{"version": version}})
	build.Set(1)
	r.MustRegister(build)
	return m
}
func (m *metrics) handler() http.Handler { return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}) }

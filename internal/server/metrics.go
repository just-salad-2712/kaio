package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/just-salad-2712/kaio/internal/scan"
)

// Metrics are the server's Prometheus metrics (spec 500 §4.6). Labels
// are fixed sets (route patterns, methods, codes, severities): never
// identities, tokens or request values.
type Metrics struct {
	reg          *prometheus.Registry
	requests     *prometheus.CounterVec
	latency      *prometheus.HistogramVec
	authFailures *prometheus.CounterVec
	rateLimited  *prometheus.CounterVec
	scans        *prometheus.CounterVec
	scanDuration prometheus.Histogram
	findings     *prometheus.GaugeVec
}

// NewMetrics registers the metrics on a new registry.
func NewMetrics() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kaio_server_requests_total", Help: "HTTP requests by route, method and status code.",
		}, []string{"route", "method", "code"}),
		latency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kaio_server_request_duration_seconds", Help: "HTTP request latency by route.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route"}),
		authFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kaio_server_auth_failures_total", Help: "Rejected requests by reason (missing, invalid, error, forbidden).",
		}, []string{"reason"}),
		rateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kaio_server_rate_limited_total", Help: "Requests rejected by the rate limit, by route.",
		}, []string{"route"}),
		scans: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kaio_server_scans_total", Help: "Doctor scans by result (success, failure).",
		}, []string{"result"}),
		scanDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "kaio_server_scan_duration_seconds", Help: "Doctor scan duration.",
			Buckets: []float64{1, 2, 5, 10, 30, 60, 120, 300},
		}),
		findings: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "kaio_server_findings", Help: "Findings of the last stored scan by severity.",
		}, []string{"severity"}),
	}
	m.reg.MustRegister(m.requests, m.latency, m.authFailures, m.rateLimited, m.scans, m.scanDuration, m.findings,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Handler serves the metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{Registry: m.reg})
}

func (m *Metrics) observe(route, method string, code int, d time.Duration) {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodHead, http.MethodOptions:
	default:
		method = "other"
	}
	m.requests.WithLabelValues(route, method, strconv.Itoa(code)).Inc()
	m.latency.WithLabelValues(route).Observe(d.Seconds())
}

// ObserveScan records a scan attempt (scan.Scanner.OnScan).
func (m *Metrics) ObserveScan(meta scan.Meta, d time.Duration, err error) {
	if err != nil {
		m.scans.WithLabelValues("failure").Inc()
		return
	}
	m.scans.WithLabelValues("success").Inc()
	m.scanDuration.Observe(d.Seconds())
	for _, sev := range []string{"info", "low", "medium", "high", "critical"} {
		m.findings.WithLabelValues(sev).Set(float64(meta.BySeverity[sev]))
	}
}

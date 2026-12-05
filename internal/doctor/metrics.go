package doctor

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/just-salad-2712/kaio/internal/prom"
)

// Querier runs PromQL instant queries. Rules only send the fixed
// templates of this package (spec 200 §4.9): never user input.
type Querier interface {
	Query(ctx context.Context, query string, at time.Time) ([]prom.Sample, error)
}

// errNoMetrics marks rules that need metrics when none are available;
// Run reports them together as platform.metrics-unavailable.
var errNoMetrics = errors.New("metrics unavailable")

// query runs a query; any failure reads as metrics being unavailable.
func (e *Env) query(ctx context.Context, q string) ([]prom.Sample, error) {
	if e.Metrics == nil {
		return nil, fmt.Errorf("%w: %s", errNoMetrics, e.metricsReason())
	}
	s, err := e.Metrics.Query(ctx, q, e.Now)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoMetrics, err)
	}
	return s, nil
}

func (e *Env) metricsReason() string {
	if e.MetricsReason != "" {
		return e.MetricsReason
	}
	return "no metrics source configured"
}

// metricsUnavailable is the rule reported instead of the metric rules
// that could not run.
var metricsUnavailable = Rule{
	ID: "platform.metrics-unavailable", Severity: Info,
	Summary:     "Rules that need Prometheus metrics did not run.",
	Remediation: "Enable the monitoring addon or set spec.metrics (url or serviceRef); the reader needs the kaio-reader-metrics Role for the Prometheus Service (kaio rbac --role reader).",
	Run:         func(context.Context, *Env) ([]Finding, error) { return nil, nil },
}

// pvcKey identifies a PVC in metric labels.
func pvcKey(labels map[string]string) string {
	return labels["namespace"] + "/" + labels["persistentvolumeclaim"]
}

// byPVC indexes samples by namespace/persistentvolumeclaim.
func byPVC(samples []prom.Sample) map[string]float64 {
	out := map[string]float64{}
	for _, s := range samples {
		if s.Labels["persistentvolumeclaim"] != "" {
			out[pvcKey(s.Labels)] = s.Value
		}
	}
	return out
}

// parseWindow parses a config duration ("14d", "48h", "2w").
func parseWindow(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil {
		if d, err := time.ParseDuration(s); err == nil {
			return d
		}
		return def
	}
	switch s[len(s)-1] {
	case 'd':
		return time.Duration(n) * 24 * time.Hour
	case 'w':
		return time.Duration(n) * 7 * 24 * time.Hour
	case 'y':
		return time.Duration(n) * 365 * 24 * time.Hour
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d
	}
	return def
}

// promDuration formats d for PromQL range selectors.
func promDuration(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return strconv.Itoa(int(d/time.Hour)) + "h"
}

// parsePercent parses "30%" into 0.30.
func parsePercent(s string, def float64) float64 {
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
	if s == "" || err != nil {
		return def
	}
	return v / 100
}

func parseDecimal(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, s != "" && err == nil
}

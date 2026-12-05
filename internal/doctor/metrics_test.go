package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/prom"
)

// fakeProm answers the fixed query templates from a table; unknown
// queries fail the test.
type fakeProm struct {
	t       *testing.T
	answers map[string][]prom.Sample
	asked   []string
}

func (f *fakeProm) Query(_ context.Context, q string, at time.Time) ([]prom.Sample, error) {
	f.asked = append(f.asked, q)
	if !at.Equal(now) {
		f.t.Errorf("query at %v, want %v", at, now)
	}
	s, ok := f.answers[q]
	if !ok {
		f.t.Errorf("unexpected query %q", q)
	}
	return s, nil
}

func pvc(name string, v float64) prom.Sample {
	return prom.Sample{Labels: map[string]string{"namespace": "apps", "persistentvolumeclaim": name}, Value: v}
}

func vol(id string, v float64) prom.Sample {
	return prom.Sample{Labels: map[string]string{"volume_id": id}, Value: v}
}

func metricsAnswers() map[string][]prom.Sample {
	return map[string][]prom.Sample{
		queryTargetsDown: {
			{Labels: map[string]string{"job": "node-exporter", "namespace": "monitoring", "instance": "192.0.2.10:9100"}},
			{Labels: map[string]string{"job": "node-exporter", "namespace": "monitoring", "instance": "192.0.2.11:9100"}},
			{Labels: map[string]string{"job": "kube-scheduler", "instance": "192.0.2.1:10259"}},
		},
		queryIntegrations: {
			{Labels: map[string]string{"namespace": "monitoring", "pod": "alertmanager-0"}, Value: 0},
			{Labels: map[string]string{"namespace": "other", "pod": "alertmanager-0"}, Value: 2},
		},
		queryPVCUsage:    {pvc("near", 0.85), pvc("full-auto", 0.95), pvc("full-fixed", 0.95), pvc("big", 0.1)},
		queryPVCCapacity: {pvc("full-auto", 10*gibBytes), pvc("near", 10*gibBytes)},
		// full-auto grows 2GiB per 6h, more than its 10% (1GiB) step.
		queryPVCGrowth: {pvc("full-auto", 2*gibBytes/(6*3600)), pvc("near", 0.1*gibBytes/(6*3600))},
		`max by (namespace, persistentvolumeclaim) (max_over_time(kubelet_volume_stats_used_bytes[14d]))`: {
			pvc("big", 10*gibBytes), pvc("young", 1*gibBytes), pvc("ignored", 1*gibBytes), pvc("sparse", 1*gibBytes), pvc("near", 9*gibBytes),
		},
		`max by (namespace, persistentvolumeclaim) (count_over_time(kubelet_volume_stats_used_bytes[14d:1h]))`: {
			pvc("big", 336), pvc("young", 336), pvc("ignored", 336), pvc("sparse", 100), pvc("near", 336),
		},
		`quantile_over_time(0.99, (sum by (volume_id) (rate(aws_ebs_csi_read_ops_total[5m]) + rate(aws_ebs_csi_write_ops_total[5m])))[14d:5m])`: {
			vol("vol-00000000000000003", 800), vol("vol-00000000000000004", 5000),
		},
		`quantile_over_time(0.99, (sum by (volume_id) (rate(aws_ebs_csi_read_bytes_total[5m]) + rate(aws_ebs_csi_write_bytes_total[5m])))[14d:5m])`: {
			vol("vol-00000000000000003", 20*(1<<20)), vol("vol-00000000000000004", 20*(1<<20)),
		},
		`count_over_time((sum by (volume_id) (rate(aws_ebs_csi_read_ops_total[5m])))[14d:1h])`: {
			vol("vol-00000000000000003", 330), vol("vol-00000000000000004", 330),
		},
	}
}

func rightsizing(pricing *v1alpha1.PricingSpec) func(*Env) {
	return func(e *Env) {
		on := true
		e.Config = &v1alpha1.Platform{}
		e.Config.Spec.Profile = v1alpha1.ProfileProduction
		e.Config.Spec.Addons.Storage = &v1alpha1.StorageAddon{Rightsizing: &v1alpha1.RightsizingSpec{
			Enabled: &on, Window: "14d", LowUsage: "30%", Headroom: "50%", Pricing: pricing,
		}}
	}
}

var prices = &v1alpha1.PricingSpec{
	Currency: "USD", PerGiBMonth: map[string]string{"gp3": "0.08", "gp2": "0.10"},
	GP3IOPSPerMonth: "0.005", GP3ThroughputMiBpsPerMonth: "0.04",
}

func withMetrics(t *testing.T, mods ...func(*Env)) func(*Env) {
	return func(e *Env) {
		e.Metrics = &fakeProm{t: t, answers: metricsAnswers()}
		for _, m := range mods {
			m(e)
		}
	}
}

func TestMetricRules(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		id   string
		mod  func(*Env)
		want []string
	}{
		// E4: one finding per scrape job.
		{"monitoring.target-down", withMetrics(t), []string{"high ScrapeJob/kube-scheduler", "high ScrapeJob/monitoring/node-exporter"}},
		{"monitoring.alertmanager-no-receivers", withMetrics(t), []string{"medium Pod/monitoring/alertmanager-0"}},
		{"monitoring.storage-ephemeral", withMetrics(t, rightsizing(nil)), []string{"medium Prometheus/monitoring/kaio-monitoring-prometheus"}},
		{"storage.pvc-near-full", withMetrics(t), []string{"high PersistentVolumeClaim/apps/full-auto", "medium PersistentVolumeClaim/apps/near"}},
		{"storage.pvc-full-no-autoscale", withMetrics(t), []string{"high PersistentVolumeClaim/apps/full-fixed"}},
		{"storage.autoscale-cooldown-risk", withMetrics(t), []string{"medium PersistentVolumeClaim/apps/full-auto"}},
		{"storage.expansion-disabled", withMetrics(t), []string{"medium StorageClass/fixed"}},
		// Rightsizing only when enabled; AC13: young, ignored and sparse PVCs are skipped.
		{"cost.pvc-oversized", withMetrics(t), nil},
		{"cost.pvc-oversized", withMetrics(t, rightsizing(nil)), []string{"low PersistentVolumeClaim/apps/big"}},
		{"cost.ebs-gp2-to-gp3", withMetrics(t, rightsizing(nil)), []string{"low StorageClass/ebs-gp2"}},
		// AC15: the busy volume needs its IOPS; only online changes are recommended.
		{"cost.ebs-gp3-overprovisioned", withMetrics(t, rightsizing(nil)), []string{"low PersistentVolume/pv-fast"}},
	} {
		var got []string
		for _, f := range fixture(t, c.id, "metrics.yaml", c.mod) {
			res := "-"
			if f.Resource != nil {
				res = f.Resource.String()
			}
			got = append(got, f.Severity.String()+" "+res)
			if len(f.Evidence) == 0 || f.Remediation == "" {
				t.Errorf("%s: incomplete %+v", c.id, f)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.id, got, c.want)
		}
	}
}

// 230-AC12 and AC14: 10% of 100Gi with 50% headroom gives 15Gi; prices
// only when pricing is set.
func TestRightsizingAmounts(t *testing.T) {
	t.Parallel()
	text := func(fs []Finding) string {
		b, _ := json.Marshal(fs)
		return string(b)
	}
	priced := text(fixture(t, "cost.pvc-oversized", "metrics.yaml", withMetrics(t, rightsizing(prices))))
	if !strings.Contains(priced, "recommended size 15Gi") || !strings.Contains(priced, "6.80 USD/month") {
		t.Errorf("priced: %s", priced)
	}
	unpriced := text(fixture(t, "cost.pvc-oversized", "metrics.yaml", withMetrics(t, rightsizing(nil))))
	if !strings.Contains(unpriced, "recommended size 15Gi") || strings.Contains(unpriced, "USD") {
		t.Errorf("unpriced: %s", unpriced)
	}
	gp2 := text(fixture(t, "cost.ebs-gp2-to-gp3", "metrics.yaml", withMetrics(t, rightsizing(prices))))
	if !strings.Contains(gp2, "2.00 USD/month") {
		t.Errorf("gp2: %s", gp2)
	}
	// (6000-3000)*0.005 + (250-125)*0.04 = 15 + 5
	gp3 := text(fixture(t, "cost.ebs-gp3-overprovisioned", "metrics.yaml", withMetrics(t, rightsizing(prices))))
	if !strings.Contains(gp3, "20.00 USD/month") || !strings.Contains(gp3, "iops 6000 -\\u003e 3000") {
		t.Errorf("gp3: %s", gp3)
	}
	orphan := text(fixture(t, "storage.pv-released-orphan", "metrics.yaml", withMetrics(t, rightsizing(prices))))
	if !strings.Contains(orphan, "8.00 USD/month") {
		t.Errorf("orphan: %s", orphan)
	}
	// minSavings drops small recommendations, only when priced.
	small := withMetrics(t, rightsizing(prices), func(e *Env) { e.Config.Spec.Addons.Storage.Rightsizing.MinSavings = "10" })
	if fs := fixture(t, "cost.pvc-oversized", "metrics.yaml", small); len(fs) != 0 {
		t.Errorf("below minSavings: %v", fs)
	}
}

// Without metrics, metric rules become one info finding, not errors and
// not guesses.
func TestMetricsUnavailable(t *testing.T) {
	t.Parallel()
	e := env(newFake(t, ""))
	e.MetricsReason = "monitoring addon not enabled"
	var rules []Rule
	for _, r := range Builtin() {
		if r.ID == "monitoring.target-down" || r.ID == "storage.pvc-near-full" || r.ID == "keda.hpa-conflict" {
			rules = append(rules, r)
		}
	}
	rep := Run(context.Background(), e, rules)
	if len(rep.Errors) != 0 || len(rep.Findings) != 1 {
		t.Fatalf("%+v", rep)
	}
	f := rep.Findings[0]
	b, _ := json.Marshal(f)
	if f.ID != "platform.metrics-unavailable" || f.Severity != Info || !strings.Contains(string(b), "monitoring addon not enabled") ||
		!strings.Contains(string(b), "monitoring.target-down, storage.pvc-near-full") {
		t.Errorf("%s", b)
	}
	// A failing query reads the same way.
	e = env(newFake(t, ""))
	e.Metrics = errQuerier{}
	rep = Run(context.Background(), e, rules)
	if len(rep.Errors) != 0 || len(rep.Findings) != 1 || rep.Findings[0].ID != "platform.metrics-unavailable" {
		t.Fatalf("%+v", rep)
	}
}

type errQuerier struct{}

func (errQuerier) Query(context.Context, string, time.Time) ([]prom.Sample, error) {
	return nil, errors.New("connection refused")
}

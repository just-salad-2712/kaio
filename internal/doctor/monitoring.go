package doctor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	monAPI          = "monitoring.coreos.com/v1"
	monitoringAddon = "monitoring"
)

// Fixed PromQL templates of the monitoring rules.
const (
	queryTargetsDown  = `up == 0`
	queryIntegrations = `sum by (namespace, pod) (alertmanager_integrations)`
)

func monitoringRules() []Rule {
	return []Rule{
		{
			ID: "monitoring.target-down", Severity: High, Addon: monitoringAddon,
			Summary:     "Prometheus cannot scrape some targets (up == 0), so their alerts and dashboards are blind.",
			Remediation: "Check the exporter pods and that Prometheus can reach them (NetworkPolicy, Service ports, TLS). Control-plane jobs are expected to be down on managed control planes and kind: disable them in the monitoring values.",
			Run:         targetDown,
		},
		{
			ID: "monitoring.alertmanager-no-receivers", Severity: Medium, Addon: monitoringAddon,
			Summary:     "Alertmanager has no configured integration: alerts fire but nobody is notified.",
			Remediation: "Configure a receiver (email, chat, paging) with an AlertmanagerConfig or the alertmanager config values; keep credentials in Secrets.",
			Run:         alertmanagerNoReceivers,
		},
		{
			ID: "monitoring.storage-ephemeral", Severity: Medium, Addon: monitoringAddon,
			Summary:     "Prometheus or Alertmanager keeps its data in an emptyDir in the production profile; a restart loses metrics history and silences.",
			Remediation: "Set spec.addons.monitoring.storage (size and class) and run kaio apply.",
			Run:         storageEphemeral,
		},
	}
}

func targetDown(ctx context.Context, e *Env) ([]Finding, error) {
	samples, err := e.query(ctx, queryTargetsDown)
	if err != nil {
		return nil, err
	}
	type group struct{ ns, job string }
	instances := map[group][]string{}
	for _, s := range samples {
		g := group{s.Labels["namespace"], s.Labels["job"]}
		instances[g] = append(instances[g], s.Labels["instance"])
	}
	keys := slices.SortedFunc(maps.Keys(instances), func(a, b group) int {
		return strings.Compare(a.ns+"/"+a.job, b.ns+"/"+b.job)
	})
	var out []Finding
	for _, g := range keys {
		ins := instances[g]
		slices.Sort(ins)
		f := Finding{
			Message:  fmt.Sprintf("%d target(s) of job %s are down", len(ins), g.job),
			Evidence: []Evidence{untrusted("up == 0", fmt.Sprintf("job=%s namespace=%s instances: %s", g.job, g.ns, strings.Join(ins[:min(len(ins), maxReportSamples)], ", ")))},
		}
		if g.ns != "" {
			f.Resource = &Resource{Kind: "ScrapeJob", Namespace: g.ns, Name: g.job}
		} else {
			f.Resource = &Resource{Kind: "ScrapeJob", Name: g.job}
		}
		out = append(out, f)
	}
	return out, nil
}

func alertmanagerNoReceivers(ctx context.Context, e *Env) ([]Finding, error) {
	samples, err := e.query(ctx, queryIntegrations)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, s := range samples {
		if s.Value > 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "Pod", Namespace: s.Labels["namespace"], Name: s.Labels["pod"]},
			Message:  fmt.Sprintf("Alertmanager %s/%s has no notification integration configured", s.Labels["namespace"], s.Labels["pod"]),
			Evidence: []Evidence{trusted("alertmanager_integrations", "%g", s.Value)},
		})
	}
	return out, nil
}

func storageEphemeral(ctx context.Context, e *Env) ([]Finding, error) {
	if !e.Production() {
		return nil, nil
	}
	var out []Finding
	for _, kind := range []string{"Prometheus", "Alertmanager"} {
		objs, err := e.List(ctx, monAPI, kind)
		if err != nil {
			return nil, err
		}
		for i := range objs {
			o := &objs[i]
			if spec, _ := o.Object["spec"].(map[string]any); spec != nil && spec["storage"] != nil {
				continue
			}
			out = append(out, Finding{
				Resource: resourceOf(o),
				Message:  fmt.Sprintf("%s %s keeps its data in an emptyDir", kind, nsName(o)),
				Evidence: []Evidence{trusted("spec.storage", "not set")},
			})
		}
	}
	return out, nil
}

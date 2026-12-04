package config

import "testing"

// 100-AC15.
func TestMetricsSource(t *testing.T) {
	t.Parallel()
	const mon = "  addons:\n    monitoring: {enabled: true}\n"
	const svc = "{namespace: monitoring, name: prometheus-operated, port: 9090}"
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"kaio with monitoring", mon + "  metrics: {source: kaio, url: \"\", serviceRef: {}, bearerTokenSecretRef: {}}\n", nil},
		{"default source is kaio", mon + "  metrics: {}\n", nil},
		{"kaio without monitoring", "  metrics: {source: kaio}\n", []want{{code: EMetricsSource, path: "spec.metrics", msgContain: "monitoring addon"}}},
		{"kaio with disabled monitoring", "  addons:\n    monitoring: {enabled: false}\n  metrics: {source: kaio}\n", []want{{code: EMetricsSource}}},
		{"kaio with url", mon + "  metrics: {source: kaio, url: \"https://prometheus.example.com\"}\n", []want{{code: EMetricsSource, msgContain: "source external"}}},
		{"external url", "  metrics: {source: external, url: \"https://prometheus.example.com\", bearerTokenSecretRef: {name: prom-token, key: token}}\n", nil},
		{"external serviceRef", "  metrics: {source: external, serviceRef: " + svc + "}\n", nil},
		{"external neither", "  metrics: {source: external}\n", []want{{code: EMetricsSource, msgContain: "exactly one"}}},
		{"external both", "  metrics: {source: external, url: \"https://prometheus.example.com\", serviceRef: " + svc + "}\n", []want{{code: EMetricsSource}}},
		{"external url must be https", "  metrics: {source: external, url: \"http://prometheus.example.com\"}\n", []want{{code: ESchemaType, path: "spec.metrics.url"}}},
		{"unknown source", "  metrics: {source: thanos}\n", []want{{code: ESchemaEnum, path: "spec.metrics.source"}}},
		{"serviceRef port bounds", "  metrics: {source: external, serviceRef: {namespace: m, name: p, port: 70000}}\n", []want{{code: ESchemaType, path: "spec.metrics.serviceRef.port"}}},
		{"serviceRef needs name", "  metrics: {source: external, serviceRef: {namespace: m, port: 9090}}\n", []want{{code: ESchemaRequired, path: "spec.metrics.serviceRef.name"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}

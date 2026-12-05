package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Rule is one doctor check. Run returns the findings of the rule; it fills
// ID, Severity defaults, Addon, Remediation and KnowledgeRef from the Rule
// when a finding leaves them empty.
type Rule struct {
	// ID is "<area>.<name>", unique.
	ID string
	// Severity is the default severity of the rule's findings.
	Severity Severity
	// Addon is the addon the rule diagnoses; empty for platform rules.
	Addon string
	// Security rules run only with --security.
	Security bool
	// Summary describes what the rule detects, in one line.
	Summary     string
	Remediation string
	Run         func(ctx context.Context, e *Env) ([]Finding, error)
}

// KnowledgeRef is the knowledge document of a rule ID (spec 001 §4.6).
func KnowledgeRef(id string) string { return "kaio://knowledge/rules/" + id }

// Options select the rules of a run.
type Options struct {
	// Security adds the security rules.
	Security bool
	// Addon restricts the run to the rules of one addon.
	Addon string
	// Rule restricts the run to one rule ID, security rules included.
	Rule string
}

// RuleError is a rule that could not run (e.g. the identity may not list a
// kind); the rest of the run continues.
type RuleError struct {
	Rule  string `json:"rule"`
	Error string `json:"error"`
}

// Report is the result of a run.
type Report struct {
	Platform string      `json:"platform,omitempty"`
	Findings []Finding   `json:"findings"`
	Errors   []RuleError `json:"errors,omitempty"`
	// Rules are the IDs of the rules that ran.
	Rules []string `json:"rules"`
}

// Max returns the highest severity in the report, or 0 without findings.
func (r *Report) Max() Severity {
	var m Severity
	for _, f := range r.Findings {
		m = max(m, f.Severity)
	}
	return m
}

// Select returns the rules of rules that o selects.
func Select(rules []Rule, o Options) []Rule {
	var out []Rule
	for _, r := range rules {
		if o.Rule != "" && r.ID != o.Rule {
			continue
		}
		if r.Security && !o.Security && o.Rule == "" {
			continue
		}
		if o.Addon != "" && r.Addon != o.Addon {
			continue
		}
		out = append(out, r)
	}
	return out
}

// Run runs rules against e. Findings are sorted by severity (highest
// first), then ID and resource, so output is stable.
func Run(ctx context.Context, e *Env, rules []Rule) *Report {
	rep := &Report{Platform: e.Platform, Findings: []Finding{}}
	var noMetrics []string
	var reason string
	for _, r := range rules {
		rep.Rules = append(rep.Rules, r.ID)
		fs, err := r.Run(ctx, e)
		if errors.Is(err, errNoMetrics) {
			noMetrics = append(noMetrics, r.ID)
			reason = err.Error()
			continue
		}
		if err != nil {
			rep.Errors = append(rep.Errors, RuleError{Rule: r.ID, Error: err.Error()})
			continue
		}
		for _, f := range fs {
			rep.Findings = append(rep.Findings, complete(r, f))
		}
	}
	// Metric rules that could not run are one info finding, not errors:
	// no guessing without data (spec 200 §4.9).
	if len(noMetrics) > 0 {
		rep.Findings = append(rep.Findings, complete(metricsUnavailable, Finding{
			Message: fmt.Sprintf("%d rule(s) need metrics and did not run", len(noMetrics)),
			Evidence: []Evidence{
				untrusted("reason", reason),
				trusted("rules", "%s", strings.Join(noMetrics, ", ")),
			},
		}))
	}
	slices.SortStableFunc(rep.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(b.Severity, a.Severity), strings.Compare(a.ID, b.ID), strings.Compare(resourceKey(a), resourceKey(b)))
	})
	return rep
}

func resourceKey(f Finding) string {
	if f.Resource == nil {
		return ""
	}
	return f.Resource.String()
}

func complete(r Rule, f Finding) Finding {
	f.ID = cmp.Or(f.ID, r.ID)
	f.Severity = cmp.Or(f.Severity, r.Severity)
	f.Addon = cmp.Or(f.Addon, r.Addon)
	f.Remediation = cmp.Or(f.Remediation, r.Remediation)
	f.KnowledgeRef = cmp.Or(f.KnowledgeRef, KnowledgeRef(f.ID))
	if f.Evidence == nil {
		f.Evidence = []Evidence{}
	}
	return f
}

// Validate checks a rule set: unique IDs of the form area.name, a default
// severity, a summary, a remediation and a Run function.
func Validate(rules []Rule) error {
	seen := map[string]bool{}
	for _, r := range rules {
		area, name, ok := strings.Cut(r.ID, ".")
		switch {
		case !ok || area == "" || name == "":
			return fmt.Errorf("rule %q: ID must be <area>.<name>", r.ID)
		case seen[r.ID]:
			return fmt.Errorf("rule %q: duplicate ID", r.ID)
		case r.Severity < Info || r.Severity > Critical:
			return fmt.Errorf("rule %q: no default severity", r.ID)
		case r.Summary == "" || r.Remediation == "" || r.Run == nil:
			return fmt.Errorf("rule %q: summary, remediation and Run are required", r.ID)
		}
		seen[r.ID] = true
	}
	return nil
}

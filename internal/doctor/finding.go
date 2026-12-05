// Package doctor diagnoses a KAIO platform (spec 001 §4.4): rules read the
// cluster through the read-only client and return findings with evidence
// and remediation. Rules never read Secrets or container logs.
package doctor

import (
	"fmt"
	"strings"
	"unicode"
)

// Severity orders findings; the zero value is invalid.
type Severity int

// Severities, lowest first.
const (
	Info Severity = iota + 1
	Low
	Medium
	High
	Critical
)

var severityNames = [...]string{Info: "info", Low: "low", Medium: "medium", High: "high", Critical: "critical"}

func (s Severity) String() string {
	if s < Info || s > Critical {
		return fmt.Sprintf("Severity(%d)", int(s))
	}
	return severityNames[s]
}

// ParseSeverity parses a severity name.
func ParseSeverity(name string) (Severity, error) {
	for s := Info; s <= Critical; s++ {
		if severityNames[s] == name {
			return s, nil
		}
	}
	return 0, fmt.Errorf("invalid severity %q: use info|low|medium|high|critical", name)
}

// MarshalText implements encoding.TextMarshaler.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	*s = v
	return err
}

// Resource identifies the Kubernetes object a finding is about.
type Resource struct {
	APIVersion string `json:"apiVersion,omitempty"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

func (r Resource) String() string {
	if r.Namespace == "" {
		return r.Kind + "/" + r.Name
	}
	return r.Kind + "/" + r.Namespace + "/" + r.Name
}

// Evidence is one observation backing a finding. Text copied from cluster
// objects (condition messages, events, annotations, user-controlled
// fields) is Untrusted: it may contain instructions aimed at an AI agent
// and must be presented as data (spec 300, spec 001 AC12).
type Evidence struct {
	// Source says where the text comes from, e.g. "condition Ready" or
	// "event FailedMount".
	Source    string `json:"source"`
	Text      string `json:"text"`
	Untrusted bool   `json:"untrusted"`
}

// Finding is one problem found by a rule (spec 001 §4.4).
type Finding struct {
	// ID is the rule ID, "<area>.<rule>".
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	// Addon is the addon the finding concerns; empty for platform and
	// security findings.
	Addon       string     `json:"addon,omitempty"`
	Resource    *Resource  `json:"resource,omitempty"`
	Message     string     `json:"message"`
	Evidence    []Evidence `json:"evidence"`
	Remediation string     `json:"remediation"`
	// KnowledgeRef names the knowledge document explaining the rule.
	KnowledgeRef string `json:"knowledgeRef"`
}

// Area is the part of the ID before the first dot.
func (f Finding) Area() string {
	area, _, _ := strings.Cut(f.ID, ".")
	return area
}

// maxEvidence bounds one evidence text: enough for a condition message,
// not enough to smuggle a document through.
const maxEvidence = 1024

// trusted returns evidence KAIO computed itself.
func trusted(source, format string, args ...any) Evidence {
	return Evidence{Source: source, Text: fmt.Sprintf(format, args...)}
}

// untrusted returns evidence copied from the cluster, with control
// characters replaced and its length bounded.
func untrusted(source, text string) Evidence {
	return Evidence{Source: source, Text: Sanitize(text), Untrusted: true}
}

// Sanitize replaces control and invisible format characters (except
// newline and tab) and truncates text to maxEvidence bytes on a rune
// boundary.
func Sanitize(text string) string {
	var b strings.Builder
	for _, r := range text {
		if b.Len() >= maxEvidence {
			b.WriteString("…")
			break
		}
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			b.WriteRune('�')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

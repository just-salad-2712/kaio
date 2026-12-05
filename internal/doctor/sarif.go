package doctor

import (
	"strings"
)

// SARIF 2.1.0 (OASIS): the subset KAIO emits. Findings are about cluster
// objects, not files, so results carry logical locations.
const (
	sarifVersion = "2.1.0"
	sarifSchema  = "https://docs.oasis-open.org/sarif/sarif/v2.1.0/errata01/os/schemas/sarif-schema-2.1.0.json"
)

// SARIFLog is the top-level SARIF object.
type SARIFLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version,omitempty"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID                   string            `json:"id"`
	ShortDescription     sarifText         `json:"shortDescription"`
	Help                 sarifText         `json:"help"`
	HelpURI              string            `json:"helpUri,omitempty"`
	DefaultConfiguration sarifRuleConfig   `json:"defaultConfiguration"`
	Properties           map[string]string `json:"properties,omitempty"`
}

type sarifRuleConfig struct {
	Level string `json:"level"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID     string          `json:"ruleId"`
	RuleIndex  int             `json:"ruleIndex"`
	Level      string          `json:"level"`
	Message    sarifText       `json:"message"`
	Locations  []sarifLocation `json:"locations,omitempty"`
	Properties map[string]any  `json:"properties"`
}

type sarifLocation struct {
	LogicalLocations []sarifLogical `json:"logicalLocations"`
}

type sarifLogical struct {
	Name               string `json:"name"`
	FullyQualifiedName string `json:"fullyQualifiedName"`
	Kind               string `json:"kind"`
}

// level maps severities to SARIF levels.
func level(s Severity) string {
	switch {
	case s >= High:
		return "error"
	case s == Medium:
		return "warning"
	default:
		return "note"
	}
}

// SARIF converts a report. rules are the rules that ran (for the
// driver's rule metadata); version is the KAIO version.
func SARIF(rep *Report, rules []Rule, version string) *SARIFLog {
	d := sarifDriver{Name: "kaio", Version: version, InformationURI: "https://github.com/just-salad-2712/kaio", Rules: []sarifRule{}}
	index := map[string]int{}
	for _, r := range rules {
		index[r.ID] = len(d.Rules)
		d.Rules = append(d.Rules, sarifRule{
			ID: r.ID, ShortDescription: sarifText{r.Summary}, Help: sarifText{r.Remediation},
			DefaultConfiguration: sarifRuleConfig{Level: level(r.Severity)},
			Properties:           map[string]string{"severity": r.Severity.String(), "knowledgeRef": KnowledgeRef(r.ID)},
		})
	}
	run := sarifRun{Tool: sarifTool{Driver: d}, Results: []sarifResult{}}
	for _, f := range rep.Findings {
		i, ok := index[f.ID]
		if !ok {
			continue
		}
		var msg strings.Builder
		msg.WriteString(f.Message)
		for _, ev := range f.Evidence {
			msg.WriteString("\n" + ev.Source + ": " + ev.Text)
		}
		res := sarifResult{
			RuleID: f.ID, RuleIndex: i, Level: level(f.Severity), Message: sarifText{msg.String()},
			Properties: map[string]any{"severity": f.Severity.String(), "remediation": f.Remediation, "evidence": f.Evidence},
		}
		if f.Resource != nil {
			res.Locations = []sarifLocation{{LogicalLocations: []sarifLogical{{
				Name: f.Resource.Name, FullyQualifiedName: f.Resource.String(), Kind: "resource",
			}}}}
		}
		run.Results = append(run.Results, res)
	}
	return &SARIFLog{Schema: sarifSchema, Version: sarifVersion, Runs: []sarifRun{run}}
}

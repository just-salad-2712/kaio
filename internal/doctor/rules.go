package doctor

// Builtin returns every built-in rule, in a stable order.
func Builtin() []Rule {
	var rules []Rule
	for _, set := range [][]Rule{certManagerRules(), kedaRules(), kyvernoRules(), platformRules(), monitoringRules(), storageRules(), storageMetricRules(), costRules(), gitopsRules(), securityRules()} {
		rules = append(rules, set...)
	}
	return rules
}

// AllRules returns every rule a finding can carry: the builtin rules and
// platform.metrics-unavailable, reported in place of metric rules that
// could not run.
func AllRules() []Rule { return append(Builtin(), metricsUnavailable) }

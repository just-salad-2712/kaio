---
title: "Policy reports with failures"
rule: kyverno.policyreport-failures
---

## Cause

Kyverno's background scans and admission reviews found resources that violate policies. KAIO installs the upstream Pod Security policies in Audit mode by default, so violations are reported rather than blocked.

## Impact

Audit-mode violations are risk, not outages: privileged pods, host namespaces or hostPath volumes weaken isolation between workloads. With Enforce, the same violations block deployments.

## References

- <https://kyverno.io/docs/policy-reports/>
- <https://kyverno.io/docs/exceptions/>
- <https://kubernetes.io/docs/concepts/security/pod-security-standards/>

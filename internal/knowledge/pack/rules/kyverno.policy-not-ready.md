---
title: "Kyverno policy not Ready"
rule: kyverno.policy-not-ready
---

## Cause

Kyverno could not load the policy: a CEL or JMESPath expression is invalid, a referenced resource kind is not served, or Kyverno lacks permissions needed by generate or mutate rules.

## Impact

The policy is neither enforced nor audited: resources it should block or report pass silently.

## References

- <https://kyverno.io/docs/troubleshooting/>
- <https://kyverno.io/docs/policy-types/>

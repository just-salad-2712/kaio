---
title: "Certificate renewal failing"
rule: cert-manager.certificate-renewal-failing
---

## Cause

The Certificate's renewal time has passed by more than an hour and it was not re-issued. cert-manager records the failing step in the Issuing condition and retries with exponential backoff, so the gap grows with every failure.

## Impact

The certificate still works until notAfter, which is what makes this failure easy to miss; this rule fires before `certificate-expiring` does.

## References

- <https://cert-manager.io/docs/troubleshooting/>
- <https://cert-manager.io/docs/usage/certificate/#renewal>

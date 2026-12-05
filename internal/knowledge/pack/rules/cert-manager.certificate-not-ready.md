---
title: "Certificate not Ready"
rule: cert-manager.certificate-not-ready
---

## Cause

cert-manager could not issue the Certificate. Each attempt creates a CertificateRequest that the referenced issuer must sign; when the issuer is not ready, rejects the request, or an ACME order is stuck, the Certificate stays not Ready and its Ready condition carries the reason.

## Impact

Workloads that mount the Certificate's Secret keep the previous certificate (or start without one, if it was never issued). New Ingress hosts and webhooks that depend on it do not get TLS.

## References

- <https://cert-manager.io/docs/troubleshooting/>
- <https://cert-manager.io/docs/usage/certificate/>

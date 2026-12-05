---
title: "cert-manager webhook unavailable"
rule: cert-manager.webhook-unavailable
---

## Cause

The cert-manager webhook Deployment has no available replica. The API server calls this webhook to validate and convert cert-manager resources.

## Impact

Creating or changing Certificates, Issuers and other cert-manager objects fails at admission, so renewals and new certificates stop.

## References

- <https://cert-manager.io/docs/troubleshooting/webhook/>

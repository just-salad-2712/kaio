---
title: "Certificate close to expiry"
rule: cert-manager.certificate-expiring
---

## Cause

cert-manager renews a Certificate at its renewal time (renewBefore before notAfter, by default a third of its duration). A certificate that is within 14 days of expiry has usually missed that renewal: the issuer fails, the ACME server rate-limits, or the Certificate was copied into the cluster by hand and is not managed by cert-manager at all.

## Impact

When the certificate expires, TLS clients reject the endpoint: user-facing outages for Ingress certificates, and failing API calls for webhook certificates.

## References

- <https://cert-manager.io/docs/usage/certificate/#renewal>
- <https://cert-manager.io/docs/reference/cmctl/#renew>

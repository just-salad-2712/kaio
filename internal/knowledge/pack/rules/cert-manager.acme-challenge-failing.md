---
title: "ACME challenge failing"
rule: cert-manager.acme-challenge-failing
---

## Cause

An ACME Challenge has not been validated for more than 10 minutes. For HTTP-01 the ACME server must reach http://<host>/.well-known/acme-challenge/ through the solver's ingress; for DNS-01 cert-manager must be able to create the TXT record and the record must propagate.

## Impact

The Certificate is not issued or renewed. Repeated failed validations count against the ACME server's rate limits.

## References

- <https://cert-manager.io/docs/troubleshooting/acme/>
- <https://cert-manager.io/docs/configuration/acme/http01/>
- <https://cert-manager.io/docs/configuration/acme/dns01/>

---
title: "CA certificate close to expiry"
rule: cert-manager.ca-issuer-expiring
---

## Cause

The certificate in a ca issuer's Secret expires in less than 30 days. cert-manager does not renew the CA of a ca issuer unless that CA is itself a cert-manager Certificate.

## Impact

Certificates signed by the CA cannot outlive it; once the CA expires, every certificate it issued becomes untrusted at the same time.

## References

- <https://cert-manager.io/docs/configuration/ca/>

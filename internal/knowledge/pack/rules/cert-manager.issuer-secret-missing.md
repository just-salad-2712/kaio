---
title: "Issuer Secret missing or invalid"
rule: cert-manager.issuer-secret-missing
---

## Cause

The issuer's status says the Secret it references (CA key pair, ACME account key, or provider credentials) does not exist or cannot be used. KAIO learns this from the issuer's condition only: it never reads Secrets.

## Impact

The issuer cannot sign anything until the Secret is restored; Certificates that depend on it stop renewing.

## References

- <https://cert-manager.io/docs/configuration/ca/>
- <https://cert-manager.io/docs/configuration/acme/>

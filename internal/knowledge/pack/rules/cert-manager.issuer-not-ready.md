---
title: "Issuer not Ready"
rule: cert-manager.issuer-not-ready
---

## Cause

An Issuer or ClusterIssuer reports Ready=False. Typical causes: an ACME account cannot be registered (unreachable or wrong server URL, invalid email), a CA issuer whose key pair is missing, or a Vault/OpenBao issuer that cannot authenticate.

## Impact

Every Certificate that references the issuer stops being issued or renewed. With KAIO, a broken defaultIssuer affects all Certificates created without an explicit issuerRef.

## References

- <https://cert-manager.io/docs/configuration/>
- <https://cert-manager.io/docs/troubleshooting/>

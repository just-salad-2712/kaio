---
title: "Runbook: cert-manager"
addon: cert-manager
---

## Certificates not issued or not renewed

1. List the Certificates that are not Ready:
   `kubectl get certificates -A` (column READY), or `kaio doctor --addon cert-manager`.
2. Describe one: `kubectl describe certificate -n <ns> <name>`. The Ready and
   Issuing conditions name the failing step.
3. Follow the chain: Certificate → CertificateRequest → (ACME) Order →
   Challenge. `kubectl get certificaterequests,orders,challenges -n <ns>`.
4. Fix the issuer if it is not Ready (`kubectl describe clusterissuer <name>`).
   With KAIO-managed issuers, change `spec.addons.cert-manager.issuers` and run
   `kaio plan` and `kaio apply`.
5. Trigger a renewal after the fix: `cmctl renew -n <ns> <name>`.

## Issuer not Ready

- ACME: check the server URL and email; the account key Secret
  (`privateKeySecretRef`) is created by cert-manager on first registration.
- CA: the referenced Secret must hold `tls.crt` and `tls.key` of the CA in the
  cert-manager namespace (ClusterIssuer) or the issuer's namespace (Issuer).
- Vault/OpenBao: check the auth method (Kubernetes auth role, AppRole) and
  that cert-manager can reach the server.

## Webhook unavailable

The API server must reach the cert-manager webhook Service on port 443
(container port 10250). Check the webhook pods, NetworkPolicies, and on private
clusters the firewall rule from the control plane to the nodes.

## Rotating a CA used by a ca issuer

Issue a new CA, distribute it to clients next to the old one (a CA bundle),
switch the issuer's Secret to the new key pair, renew the leaf certificates,
then remove the old CA from the bundle once no certificate it signed remains.

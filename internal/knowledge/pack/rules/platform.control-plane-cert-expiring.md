---
title: "Control-plane certificates close to expiry"
rule: platform.control-plane-cert-expiring
---

## Cause

The API server's serving certificate, seen in the TLS handshake KAIO already performs, expires in less than 30 days. On kubeadm clusters, control-plane certificates are valid for one year and are renewed only by `kubeadm certs renew` or a control-plane upgrade.

## Impact

When they expire, kubectl, controllers and kubelets can no longer talk to the API server: the whole cluster stops being manageable.

## References

- <https://kubernetes.io/docs/tasks/administer-cluster/kubeadm/kubeadm-certs/>

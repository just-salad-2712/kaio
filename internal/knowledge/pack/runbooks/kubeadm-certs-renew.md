---
title: "Runbook: renew kubeadm control-plane certificates"
---

## When

`platform.control-plane-cert-expiring` reports that the API server's
certificate expires soon. kubeadm issues control-plane certificates valid for
one year; `kubeadm upgrade apply` renews them, so clusters that are not
upgraded yearly must renew them by hand. KAIO cannot do this: it requires
access to the control-plane nodes.

## Steps (each control-plane node)

1. Check the expiry: `sudo kubeadm certs check-expiration`.
2. Back up `/etc/kubernetes/pki` and `/etc/kubernetes/*.conf`.
3. Renew: `sudo kubeadm certs renew all`.
4. Restart the control-plane static pods so they load the new certificates:
   move the manifests out of `/etc/kubernetes/manifests`, wait about 20 seconds
   for the pods to stop, and move them back.
5. Update your kubeconfig if it embeds the admin certificate
   (`/etc/kubernetes/admin.conf`).
6. Verify: `kaio doctor` no longer reports the finding.

## Notes

- The cluster CA is valid for 10 years and is not renewed by these steps.
- Managed control planes (EKS, AKS, GKE) rotate these certificates
  themselves; the rule does not run there.

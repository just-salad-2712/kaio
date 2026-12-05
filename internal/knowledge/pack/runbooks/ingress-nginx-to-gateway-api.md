---
title: "Runbook: migrate from ingress-nginx to Gateway API"
---

## Why

The community ingress-nginx controller was retired in March 2026 and receives
no security fixes. Gateway API is the Kubernetes standard for ingress traffic
and is implemented by several maintained controllers.

## Plan

1. Inventory: `kubectl get ingress -A -o wide` and filter on the
   ingress-nginx IngressClass. List the `nginx.ingress.kubernetes.io/*`
   annotations in use: each needs an equivalent (filters, policies) or a
   decision to drop it.
2. Choose a Gateway API implementation that supports the features you use
   (TLS termination, header matching, rewrites, rate limits).
3. Install it next to ingress-nginx. Create a Gateway with a new load
   balancer address.
4. Convert Ingresses to HTTPRoutes (the `ingress2gateway` tool produces a
   first draft) and review every annotation by hand.
5. With cert-manager, enable Gateway API support and move certificate
   annotations to the Gateway.
6. Test each host against the new address (`curl --resolve`).
7. Switch DNS host by host, keeping both controllers until traffic on the old
   address drops to zero.
8. Remove the Ingress objects and uninstall ingress-nginx.

## Notes

- Snippet annotations (`configuration-snippet`, `server-snippet`) have no
  direct equivalent and were a common source of vulnerabilities; replace them
  with explicit route filters or policies.
- Keep the old controller patched with network restrictions until the
  migration is complete.

---
title: "Retired ingress-nginx controller"
rule: platform.ingress-nginx-retired
---

## Cause

The community ingress-nginx controller (controller k8s.io/ingress-nginx, images from registry.k8s.io/ingress-nginx) runs in the cluster. The project was retired in March 2026 and no longer receives security fixes. Vendor-maintained NGINX controllers are not affected.

## Impact

Every vulnerability found from now on stays open on an internet-facing component.

## References

- <https://gateway-api.sigs.k8s.io/guides/migrating-from-ingress/>

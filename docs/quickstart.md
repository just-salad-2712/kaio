# Quickstart

Install KAIO's default platform (cert-manager, kube-prometheus-stack, KEDA,
Kyverno) on a local kind cluster, look at it, and remove it again. CI runs
every `sh` block of this page on kind (`test/e2e/quickstart_test.go`,
spec 001 AC18); blocks marked *not run in CI* are the ones CI does for
itself.

You need: Docker, [kind](https://kind.sigs.k8s.io/), and the `kaio` CLI
from a release ([verify it first](user/verify.md)).

## 1. A cluster

<!-- ci: skip (CI creates its own kind cluster) -->
```sh
kind create cluster --name kaio-demo
kubectl config use-context kind-kaio-demo
```

## 2. A config

`kaio init` writes a commented `kaio.yaml` for the `dev` profile;
`validate` checks it offline.

```sh
kaio init --name demo-cluster
kaio validate
```

## 3. Plan and apply

`plan` shows what would change and changes nothing. `apply` installs the
addons in dependency order, wires them together (cert-manager issuers,
Prometheus scraping, KEDA's Prometheus address) and waits until they are
ready.

```sh
kaio plan
kaio apply
kaio status
```

## 4. Diagnose

`doctor` runs the read-only rules; `--fail-on high` makes it a CI gate.
`knowledge search` looks up the runbooks behind the findings.

```sh
kaio doctor
kaio doctor --security --fail-on critical
kaio knowledge search "certificate not ready"
```

Next, connect an AI assistant with `kaio mcp serve` ([mcp.md](user/mcp.md))
or open the read-only Web UI with `kaio ui` ([web-ui.md](user/web-ui.md)).

## 5. Clean up

`uninstall` removes the wiring, then every release in reverse order; CRDs
stay unless you add `--purge`.

```sh
kaio uninstall --yes --purge
```

<!-- ci: skip (CI deletes its own cluster) -->
```sh
kind delete cluster --name kaio-demo
```

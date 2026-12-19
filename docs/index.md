---
title: Home
---

# bigbang-operator

The operator reconciles a `Package` custom resource into the same Istio and
NetworkPolicy resources that Big Bang's
[bb-common](https://repo1.dso.mil/big-bang/product/packages/bb-common) Helm
chart renders — but as a controller: continuously applied, drift-recovered,
pruned on spec change, with status conditions instead of `helm status`.

A `Package` spec is intentionally shaped like bb-common's values. If you know
how to write `networkPolicies:` / `istio:` / `routes:` blocks for bb-common,
you already know the Package API.

[Quickstart](getting-started.md){ .md-button .md-button--primary }
[Install](installation.md){ .md-button }

## How it works

```mermaid
flowchart LR
  pkg["Package"] --> op(["bigbang-operator"])
  cm["Global ConfigMap<br/>(shared definitions)"] -.-> op
  op --> np["NetworkPolicy"]
  op --> pa["PeerAuthentication"]
  op --> sc["Sidecar"]
  op --> ap["AuthorizationPolicy"]
  op --> vs["VirtualService"]
  op --> se["ServiceEntry"]
```

A `Package` describes a workload's network posture. The operator generates
the resources in the Package's namespace, server-side applies them, prunes
whatever the spec no longer asks for, and reports the result on the
Package's `Ready` condition.

```yaml
apiVersion: bigbang.dev/v1alpha1
kind: Package
metadata:
  name: example-app
  namespace: example-app
spec:
  istio:
    enabled: true          # STRICT-mTLS PeerAuthentication
  networkPolicies:
    enabled: true          # deny-all baseline + targeted allows
```

That minimal spec emits one `PeerAuthentication` and seven baseline
NetworkPolicies. The [quickstart](getting-started.md) walks through it on a
live cluster.

## What a Package controls

| Spec section | Emits | Guide |
|---|---|---|
| `spec.networkPolicies` | Default deny/allow policies, shorthand `k8s` / `cidr` / `definition` / `literal` rules, raw passthrough policies | [Network policies](network-policies.md) |
| `spec.routes` | `VirtualService` + `ServiceEntry` per inbound route, gateway NetworkPolicy and AuthorizationPolicy, outbound `ServiceEntry`, egress waypoint binding | [Routes](routes.md) |
| `spec.istio.authorizationPolicies` | Default, shorthand-generated, per-route, and custom `AuthorizationPolicy` resources | [Authorization policies](authorization-policies.md) |
| `spec.istio` | `PeerAuthentication`, `Sidecar`, custom `ServiceEntry` resources, ambient-mode behavior | [Istio and ambient mode](istio.md) |

Definitions, ingress defaults, and gateway settings shared by every Package
in the cluster live in the [global configuration](global-config.md). The
operator manages persistent resources only; networking for Helm hook Jobs is
covered in [Helm hook networking](helm-hook-jobs.md).

## Where to go next

<div class="grid cards" markdown>

-   :material-rocket-launch-outline: **New here**

    ---

    Install the chart and reconcile a first Package in a few minutes.

    [Quickstart](getting-started.md)

-   :material-swap-horizontal: **Coming from bb-common**

    ---

    What carries over unchanged, and the few deliberate differences.

    [Migrating from bb-common](migrating-from-bb-common.md)

-   :material-cog-outline: **Running the operator**

    ---

    Reconcile flow, status conditions, metrics, and what to check when a
    Package is not Ready.

    [Controller behavior](controller.md) · [Troubleshooting](troubleshooting.md)

-   :material-source-pull: **Contributing**

    ---

    Local development loops, tests, and how these docs are built.

    [Development](development.md)

</div>

## Examples and design history

Complete example Packages live in
[`config/samples/`](https://github.com/rjferguson21/bigbang-operator/tree/main/config/samples),
including ones shaped after Big Bang's kiali and loki values.

These docs describe what the operator does today. The reasoning behind the
design is recorded in
[`plan/`](https://github.com/rjferguson21/bigbang-operator/tree/main/plan).

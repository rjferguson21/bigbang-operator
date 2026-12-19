# Installation

The operator ships as a container image and a Helm chart, both published to
GHCR by the release pipeline:

- **Image**: `ghcr.io/rjferguson21/bigbang-operator`
- **Chart**: `oci://ghcr.io/rjferguson21/charts/bigbang-operator`

The image is a multi-arch manifest (`linux/amd64` and `linux/arm64`).

## Requirements

- Helm 4 (see [below](#install-with-helm)).
- Istio's CRDs present in the cluster. The operator watches the Istio kinds
  it manages (`PeerAuthentication`, `AuthorizationPolicy`, `VirtualService`,
  `ServiceEntry`, `Sidecar`).

## Install with Helm

Helm 4 is the supported CLI baseline; CI and release publishing use **4.3.1**.
Check your client with `helm version --short` before installing. The chart remains
`apiVersion: v2`, and its OCI coordinates are unchanged.

```sh
helm install bigbang-operator \
  oci://ghcr.io/rjferguson21/charts/bigbang-operator \
  --version 0.8.0 \
  --namespace bigbang-operator --create-namespace
```

The chart bundles the Package CRD (under `templates/crds/`), so a plain
`helm install` is the whole story — no separate CRD step.

Verify:

```sh
kubectl -n bigbang-operator get deploy
kubectl get crd packages.bigbang.dev
```

Then apply a first Package — the [quickstart](getting-started.md) has one
ready to paste.

### On a Big Bang cluster

Big Bang's Kyverno `restrict-image-registries` policy blocks images from
ghcr.io, so the default install is rejected. Pick one:

=== "Development: PolicyException"

    Apply the PolicyException from this repository, then install as above.
    It exempts the `bigbang-operator` namespace only.

    ```sh
    kubectl apply -f hack/local-dev/policy-exception.yaml
    ```

    !!! warning
        Intended for development clusters. Do not apply it in production.

=== "Production: approved registry"

    Point the chart at an image in an approved registry, such as an
    Iron Bank-hardened build:

    ```sh
    helm install bigbang-operator \
      oci://ghcr.io/rjferguson21/charts/bigbang-operator \
      --version 0.8.0 \
      --namespace bigbang-operator --create-namespace \
      --set image.repository=registry1.dso.mil/ironbank/big-bang/bigbang-operator
    ```

## Moving from Helm 3

Existing Helm 3 releases can be upgraded in place with Helm 4; retain their release
name, namespace, and values. Helm 4 preserves the previous apply strategy for
upgrades and rollbacks, while new installs default to server-side apply.

When readiness matters, use `--wait=watcher`. Without an explicit wait strategy,
Helm waits for hooks only. Package reconciliation is asynchronous: also use
`kubectl wait package/<name> -n <namespace> --for=condition=Ready --timeout=120s`
when subsequent work depends on generated policies.

External scripts should replace deprecated `--atomic` with `--rollback-on-failure`
and `--force` with `--force-replace`. Registry login takes the hostname (`ghcr.io`),
without `https://` or `oci://`. Review custom plugins and post-renderers against
the [Helm 4 migration guidance](https://helm.sh/docs/overview/).

Existing installations do not need to be uninstalled to change the CLI version; uninstall
removes the Package CRD and its instances, as described below.

For upgrades from the retired helper chart, follow the
[hook networking migration notes](helm-hook-jobs.md#migrating-from-the-retired-helper).

## Helm chart reference

### What the chart renders

| Resource | Notes |
|---|---|
| Deployment | the controller manager; flags wired from values below |
| ServiceAccount | named after the release fullname (not configurable) |
| ClusterRole / ClusterRoleBinding | management of the six emitted kinds plus narrow extras — see [Controller behavior](controller.md#rbac) |
| Role / RoleBinding | leader-election leases in the release namespace |
| Package CRD | from `templates/crds/`, synced from `config/crd/bases` |
| ConfigMap (optional) | the [global config](global-config.md), only when `globalConfig.create: true` |

### Values

| Key | Default | Purpose |
|---|---|---|
| `image.repository` | `ghcr.io/rjferguson21/bigbang-operator` | override for Iron Bank or a mirror |
| `image.tag` | matches the chart version | pinned by the release pipeline |
| `image.pullPolicy` | `IfNotPresent` | |
| `imagePullSecrets` | `[]` | |
| `replicas` | `1` | >1 requires `leaderElection.enabled: true` |
| `resources` | 100m/128Mi requests, 500m/512Mi limits | |
| `leaderElection.enabled` | `true` | |
| `metrics.bindAddress` | `:8443` | `0` disables the metrics endpoint |
| `metrics.secure` | `true` | HTTPS + authn/authz on `/metrics` |
| `healthProbe.bindAddress` | `:8081` | liveness/readiness |
| `globalConfig.name` | `bigbang-operator-global` | the shared ConfigMap's name; namespace is always the release namespace |
| `globalConfig.create` | `false` | render the ConfigMap from this chart |
| `globalConfig.egressDefinitions` | `{}` | shared egress definitions (see [Global configuration](global-config.md)) |
| `globalConfig.ingressDefinitions` | `{}` | shared ingress definitions |
| `globalConfig.routes` | `{}` | shared `defaults.inbound.gateways` |
| `globalConfig.gateways` | `{}` | gateway references mapped to pod selectors and ServiceAccounts |
| `podSecurityContext` / `containerSecurityContext` | restricted (non-root, no privilege escalation, all caps dropped, read-only rootfs) | |
| `nodeSelector` / `tolerations` / `affinity` | empty | standard scheduling knobs |

### Shared definitions from values

With `globalConfig.create: true` the chart renders the global ConfigMap
directly from values, so central definitions live in your release values:

```yaml
globalConfig:
  create: true
  egressDefinitions:
    elasticsearch:
      ports:
        - port: 9200
          protocol: TCP
      to:
        - namespaceSelector: {}
          podSelector:
            matchLabels:
              common.k8s.elastic.co/type: elasticsearch
```

## Uninstall

```sh
helm uninstall bigbang-operator -n bigbang-operator
```

!!! danger "The CRD is uninstalled with the chart"
    The CRD lives in `templates/crds/` (a regular template, not Helm's
    install-once `crds/` root), so `helm uninstall` deletes
    `packages.bigbang.dev`. That deletes every Package in the cluster, and
    garbage collection then removes every generated NetworkPolicy and Istio
    resource.

To keep your Packages across a reinstall, back them up first and re-apply
them afterwards:

```sh
kubectl get packages -A -o yaml > packages-backup.yaml
```

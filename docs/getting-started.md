# Quickstart

Install the operator, reconcile a first `Package`, and watch it react to a
spec change. Takes a few minutes on any cluster where you can install a Helm
chart.

!!! note "Prerequisites"
    - A Kubernetes cluster, with `kubectl` and `helm` pointed at it.
    - Istio's CRDs installed. The operator watches the Istio kinds it
      manages, so it needs them present. A Big Bang cluster already has
      them.
    - On a Big Bang cluster, Kyverno blocks images from ghcr.io by default —
      see [Installation](installation.md#on-a-big-bang-cluster) first.

## 1. Install the operator

```sh
helm install bigbang-operator \
  oci://ghcr.io/rjferguson21/charts/bigbang-operator \
  --version 0.3.2 \
  --namespace bigbang-operator --create-namespace
```

The chart includes the `Package` CRD. Confirm both landed:

```sh
kubectl -n bigbang-operator rollout status deploy/bigbang-operator-bigbang-operator
kubectl get crd packages.bigbang.dev
```

## 2. Apply a Package

```sh
kubectl create namespace my-app
kubectl apply -f - <<'EOF'
apiVersion: bigbang.dev/v1alpha1
kind: Package
metadata:
  name: my-app
  namespace: my-app
spec:
  istio:
    enabled: true
  networkPolicies:
    enabled: true
    ingress:
      to:
        my-app:8080:
          from:
            definition:
              gateway: true
EOF
```

This asks for three things: STRICT mTLS, the baseline NetworkPolicies, and
one extra policy admitting the Istio ingress gateway to `my-app` pods on
port 8080.

## 3. See what it generated

```console
$ kubectl get packages -n my-app
NAME     READY   REASON             AGE
my-app   True    ResourcesApplied   5s

$ kubectl -n my-app get networkpolicy,peerauthentication -o name
networkpolicy.networking.k8s.io/allow-ingress-to-my-app-tcp-port-8080-from-gateway
networkpolicy.networking.k8s.io/default-egress-allow-all-in-ns
networkpolicy.networking.k8s.io/default-egress-allow-istiod
networkpolicy.networking.k8s.io/default-egress-allow-kube-dns
networkpolicy.networking.k8s.io/default-egress-deny-all
networkpolicy.networking.k8s.io/default-ingress-allow-all-in-ns
networkpolicy.networking.k8s.io/default-ingress-allow-prometheus-to-istio-sidecar
networkpolicy.networking.k8s.io/default-ingress-deny-all
peerauthentication.security.istio.io/default-peer-auth
```

`READY True / ResourcesApplied` means every resource was applied and nothing
stale is left behind. If you see `False` instead, the `REASON` column and
the condition message say why — see [Troubleshooting](troubleshooting.md).

## 4. Change the spec

The operator keeps the cluster matching the spec in both directions.

=== "Add a rule"

    Allow `my-app` to call an API in another namespace:

    ```sh
    kubectl -n my-app patch package my-app --type merge -p '
    spec:
      networkPolicies:
        egress:
          from:
            my-app:
              to:
                k8s:
                  backend/api:8080: true
    '
    ```

    A new policy,
    `allow-egress-from-my-app-to-ns-backend-pod-api-tcp-port-8080`,
    appears.

=== "Remove a rule"

    Delete that `egress` block from the spec
    (`kubectl -n my-app edit package my-app`) and the policy is pruned on
    the next reconcile — no manual cleanup.

=== "Tamper with the output"

    ```sh
    kubectl -n my-app delete networkpolicy default-ingress-deny-all
    ```

    The operator notices and restores it. Generated resources are owned by
    the Package; change the spec, not the output.

## 5. Clean up

```sh
kubectl delete namespace my-app
```

Deleting a Package (or its namespace) garbage-collects everything it
generated.

!!! warning "Uninstalling the chart deletes the CRD"
    `helm uninstall` removes `packages.bigbang.dev`, and with it every
    Package and every generated resource in the cluster. See
    [Uninstall](installation.md#uninstall) before removing the operator from
    a cluster with live Packages.

## Next steps

- Shape traffic with the shorthand rules in
  [Network policies](network-policies.md).
- Expose a service through an ingress gateway with [Routes](routes.md).
- Moving existing bb-common values? Start with
  [Migrating from bb-common](migrating-from-bb-common.md).

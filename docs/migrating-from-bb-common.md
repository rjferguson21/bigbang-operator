# Migrating from bb-common

The Package spec is shaped after bb-common's values on purpose: for the
covered surface, a bb-common values block moves under `spec.` essentially
unchanged, and the emitted resources match bb-common's render — same names,
same specs, same labels/annotations (verified by side-by-side
`helm template` diffs; the parity audit trail is in
[`TODOS.md`](https://github.com/rjferguson21/bigbang-operator/blob/main/TODOS.md)).

=== "bb-common values"

    ```yaml
    networkPolicies:
      enabled: true
      ingress:
        to:
          my-app:8080:
            from:
              definition:
                gateway: true
    ```

=== "Package"

    ```yaml
    apiVersion: bigbang.dev/v1alpha1
    kind: Package
    metadata:
      name: my-app
      namespace: my-app
    spec:
      networkPolicies:
        enabled: true
        ingress:
          to:
            my-app:8080:
              from:
                definition:
                  gateway: true
    ```

## What you gain

- Continuous reconciliation: drift (deleted/edited resources) is repaired,
  not discovered at the next `helm upgrade`.
- Prune on spec change, GC on Package delete (owner references).
- `Ready` status conditions with failure reasons, warning Events for
  unsupported fields, Prometheus metrics.
- Reconcile-time validation for routes (bb-common fails at render; the
  operator fails the Package's Ready condition with a precise message).

## Known divergences

Account for these differences when migrating:

| Area | bb-common | operator |
|---|---|---|
| `defaultsAsHooks` | emits Helm-hook copies of default policies | ignored with an `UnsupportedField` warning; persistent defaults still reconcile |
| Helm templating in route `hosts`/`service` (`{{ .Values.domain }}`) | supported via `tpl` | requires resolved strings in the Package spec |
| De-duplication | identical kind/name collisions renamed `-deduped-N` | not implemented; SSA makes a collision last-write-wins |
| Gateway selector and identity | derived from gateway naming conventions | configurable through shared [gateway definitions](routes.md#gateway-defaults-and-identities); legacy fallback uses `app.kubernetes.io/name` only |
| Outbound `egressGateway` | any `<namespace>/<name>` waypoint per route or Package | one cluster-wide waypoint from the global config; Package values may only opt out (`false`) or repeat that waypoint; non-ambient Packages are never bound |
| Outbound `exportTo` | defaults to `["."]` | passed through only when set (Istio default: all namespaces); ignored for waypoint-bound routes |
| Waypoint-bound outbound objects | ServiceEntry and AuthorizationPolicy per route, in the Package namespace | one ServiceEntry per host and one AuthorizationPolicy per route, in the waypoint namespace, so Packages can share a host |
| Proto zero values | writes `action: ALLOW`, `location: MESH_EXTERNAL`, `resolution: NONE` explicitly | omits them (they are proto defaults); Istio behavior identical |
| `selfTest` | Helm template self-test harness | not applicable |
| `kubeAPI` definition ports | render-time `lookup` | reconcile-time lookup of the same Service; identical result, but stays current if the Service changes |

## Migration checklist

1. Move your `networkPolicies:` / `istio:` / `routes:` values under a
   Package's `spec:`.
2. Resolve templated hostnames before submitting the Package, using your chart
   template, literals, or a kustomize/GitOps substitution.
3. If you used `literal` rules or shorthand `metadata`, they work as-is.
4. Remove `defaultsAsHooks` and arrange [hook networking](helm-hook-jobs.md) in
   the application chart or deployment workflow. Hook annotations on generated
   resources do not give the operator Helm lifecycle behavior.
5. Apply, then check `kubectl get package <name>` for `Ready=True` and
   diff the emitted resources against your previous Helm render if you want
   belt-and-suspenders.

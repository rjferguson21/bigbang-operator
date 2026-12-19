# Troubleshooting

Start with the Package itself — the operator reports almost everything
there.

```sh
kubectl get packages -A                           # READY / REASON per Package
kubectl get packages -A -o wide                   # adds the MESSAGE column
kubectl -n <ns> describe package <name>           # conditions + Warning events
```

## Package is not Ready

`READY False` always comes with a reason naming the reconcile step that
failed and a message carrying the underlying error.

| Reason | Step that failed | Usual cause |
|---|---|---|
| `GenerationFailed` | Turning the spec into resources | Something in the spec is invalid — see the table below |
| `EgressConflict` | Checking waypoint-bound outbound routes against other Packages | An older Package routes the same host with a different `location`, `resolution`, or port protocol; the message names it — see [Egress waypoint](routes.md#egress-waypoint) |
| `ApplyFailed` | Server-side apply | The API server rejected a generated object; the message carries its error |
| `PruneFailed` | Deleting resources the spec no longer wants | Usually RBAC or API server availability |

The message is prefixed with the spec path it came from, for example
`networkPolicies.egress.from.my-app.to.definition: ...`.

### Common `GenerationFailed` messages

| Message contains | Meaning | Fix |
|---|---|---|
| `egress definition "x" not found` / `ingress definition "x" not found` | A `definition:` rule names something that is not built in, shared, or package-local | Fix the typo, or add the definition — see [Definitions](network-policies.md#definitions) |
| `global config unreadable` | The global ConfigMap exists but does not parse, so shared definitions cannot be trusted | Fix the ConfigMap — see [failure modes](global-config.md#failure-modes) |
| `gateways[] must be non-empty when enabled` | An inbound route is missing required fields | Routes need `gateways`, `service`, and `port` — see [route validation](routes.md#validation) |
| `custom[N]: name is required` | A custom AuthorizationPolicy or ServiceEntry has no `name` | Add one |

Custom Istio specs and advanced `http[]` route entries are decoded into the
real Istio types, so an unknown or misspelled field also fails here rather
than being applied silently.

!!! tip
    Fixing the spec is enough. A new generation is reconciled immediately;
    there is nothing to restart or clear.

## My change to a generated resource keeps reverting

That is the operator working as designed. Every generated resource is owned
by its Package and re-applied on any drift, so `kubectl edit` on a
NetworkPolicy or Istio resource loses. Change the Package spec instead. For
anything the shorthand cannot express, use the passthrough forms:
[`additionalPolicies`](network-policies.md#raw-passthrough) for
NetworkPolicies and [custom policies](authorization-policies.md#4-custom-policies)
for AuthorizationPolicies.

## A field I set seems to do nothing

Check the Package's events. Fields that are accepted for bb-common
compatibility but have no operator equivalent raise a Warning rather than
failing:

```sh
kubectl -n <ns> get events --field-selector reason=UnsupportedField
```

Today that covers `networkPolicies.defaultsAsHooks`; the operator does not
manage Helm hooks, so see [Helm hook networking](helm-hook-jobs.md). See the
[known divergences](migrating-from-bb-common.md#known-divergences) for the
full list of bb-common behavior the operator does not reproduce.

## Traffic is blocked that I expected to be allowed

1. List what the Package actually generated:

    ```sh
    kubectl -n <ns> get package <name> -o jsonpath='{range .status.appliedResources[*]}{.kind}/{.name}{"\n"}{end}'
    ```

2. Remember the baseline is deny-all in both directions; only same-namespace
   traffic, DNS, and the Istio control-plane allowances are open by default
   — see [default policies](network-policies.md#default-policies).
3. With AuthorizationPolicies enabled (or under ambient mode), traffic must
   pass **both** the NetworkPolicy and the L7
   [AuthorizationPolicy](authorization-policies.md) layers.
4. Shorthand rules select pods by `app.kubernetes.io/name`. If your pods use
   different labels, set a
   [`podSelector` override](network-policies.md#local-pod-selector-override).

## Two Packages in one namespace fight over resources

Default resource names (`default-egress-deny-all`, `default-peer-auth`, …)
are fixed, so two Packages in the same namespace generate the same names and
overwrite each other. Set `prependReleaseName: true` in each of the
`istio`, `networkPolicies`, and `routes` sections you use so names are
prefixed with the Package name.

## Shared definition edits are not picked up

- Confirm the ConfigMap name and namespace match what the operator watches —
  by default `bigbang-operator-global` in the operator's own namespace. See
  [location and discovery](global-config.md#location-and-discovery).
- A package-local definition of the same name shadows the shared one. See
  [precedence](global-config.md#precedence).

## The operator pod will not start on Big Bang

Kyverno's `restrict-image-registries` policy blocks ghcr.io images. Either
apply the development PolicyException or point the chart at an approved
registry — both are covered in
[Installation](installation.md#on-a-big-bang-cluster).

## Operator logs and metrics

```sh
kubectl -n bigbang-operator logs deploy/bigbang-operator-bigbang-operator -f
```

The Deployment is named `<release>-bigbang-operator`. Reconcile counts by
outcome, durations, and applied-resource gauges are exported as Prometheus
metrics — see [Metrics](controller.md#metrics).

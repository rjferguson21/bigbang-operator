# Controller behavior

What the reconciler does beyond rendering manifests — the part a Helm chart
can't do.

## Reconcile flow

```mermaid
flowchart LR
  spec["Package spec"] --> gen["Generate"]
  gen --> apply["Apply<br/><small>server-side</small>"]
  apply --> prune["Prune"]
  prune --> ok(["Ready=True"])
  gen -. "GenerationFailed<br/>EgressConflict" .-> bad(["Ready=False<br/>Stalled=True"])
  apply -. ApplyFailed .-> bad
  prune -. PruneFailed .-> bad
```

1. **Generate** — `pkg/generator` turns the Package spec into a deterministic
   object slice (pure function: same spec → same objects).
2. **Apply** — each object is server-side applied with field manager
   `bigbang-operator` and `ForceOwnership`.
3. **Prune** — anything carrying this package's label that the latest
   generation no longer wants is deleted.
4. **Status** — `Ready` condition, `observedGeneration`, and an
   `appliedResources` summary land on the Package.

A failure at any step short-circuits with `Ready=False`, `Stalled=True`, and
a reason of `GenerationFailed`, `EgressConflict`, `ApplyFailed`, or
`PruneFailed` (the message
carries the underlying error). `observedGeneration` is stamped either way —
it means "this generation was processed", not "applied successfully".

## Status conditions (kstatus)

Package status follows the
[kstatus conventions](https://github.com/kubernetes-sigs/cli-utils/tree/master/pkg/kstatus),
so tooling built on it — `kubectl apply --wait` via cli-utils, Flux health
checks, ArgoCD — computes the right phase:

| State | Conditions | kstatus |
|---|---|---|
| New generation being processed | `Reconciling=True` | `InProgress` |
| Reconcile failed | `Ready=False`, `Stalled=True` | `Failed` |
| Reconciled | `Ready=True` only | `Current` |

`Reconciling` and `Stalled` are abnormal-true: they're removed, not set
False, when they don't apply. `kubectl wait --for=condition=Ready
package/<name>` works as expected.

## Drift recovery

The controller `Owns()` every kind it emits — NetworkPolicy,
PeerAuthentication, AuthorizationPolicy, VirtualService, ServiceEntry,
Sidecar. Deleting or mutating a generated resource triggers a reconcile that
restores it.

!!! warning "Don't edit generated resources"
    `kubectl edit` fights with the operator and loses (`ForceOwnership`).
    Change the Package spec instead.

## Pruning

Label-driven, not state-file-driven: every emitted object carries
`bigbang.dev/package: <name>`, and prune lists the six managed kinds in the
package's namespace by that label, deleting anything absent from the desired
set. Shrinking the spec (removing a route, a shorthand rule, an additional
policy) garbage-collects the corresponding resources on the next reconcile.

Deleting the Package itself cleans up via owner references — every emitted
object is owned by the Package, so apiserver GC handles teardown. No
finalizer.

## The kubeAPI Service lookup

The built-in `kubeAPI` egress definition restricts ports to the API server's
real target ports. The controller resolves them from the
`default/kubernetes` Service — the reconcile-time equivalent of bb-common's
render-time `lookup` — using the uncached API reader (one GET, no
cluster-wide Service informer), and only when a Package actually references
the definition. Lookup failure degrades to all-ports, same as bb-common when
its lookup returns nothing.

## Shared egress

Outbound routes bound to the egress waypoint render cluster-wide, not per
Package (see [Routes](routes.md#egress-waypoint)). A second controller,
`egress`, owns them: on any Package create, delete, or generation change, a
change to the global config, or drift on a shared object, it lists every
Package, plans the shared ServiceEntries and AuthorizationPolicies in the
waypoint namespace, applies them, and prunes the ones labeled
`bigbang.dev/egress: shared` that are no longer wanted. They have no owner
reference, so this prune, not garbage collection, removes them when a
Package goes away. While the global config is unreadable it changes nothing.

The Package controller runs the same plan to judge its own Package: if its
bound routes conflict with an older Package's, it stops with
`EgressConflict` before applying anything. A generation change on any
Package re-checks every Package with outbound routes, so a conflict clears
once the other side changes.

## Global config watch

Shared egress/ingress definitions, ingress defaults, and gateway definitions
live in the `bigbang-operator-global` ConfigMap
(see [Global configuration](global-config.md)).
The controller watches that single object — the informer is field-selected
to its name and namespace, so no cluster-wide ConfigMap cache — and any
change re-enqueues every Package, so edits propagate to generated
NetworkPolicies without touching the Packages themselves. Disabled entirely
when `--global-config-namespace` is empty (e.g. `make run` outside a pod
without `POD_NAMESPACE`).

## Events

Spec fields that are accepted but deliberately not honored produce a Warning
event on the Package rather than a silent no-op:

```text
Warning  UnsupportedField  networkPolicies.defaultsAsHooks is ignored: the operator
                           only reconciles persistent policies and does not manage Helm hooks
```

## Metrics

Served on `/metrics`:

| Metric | Type | Labels |
|---|---|---|
| `bigbang_operator_reconcile_total` | counter | `namespace`, `name`, `outcome` (`success` \| `generation_failed` \| `apply_failed` \| `prune_failed`) |
| `bigbang_operator_reconcile_duration_seconds` | histogram | `namespace`, `name` |
| `bigbang_operator_applied_resources` | gauge | `namespace`, `name` |

## RBAC

The chart's ClusterRole grants full management of the six emitted kinds plus
two narrow extras: `get` on Services (the kubeAPI lookup) and
`create`/`patch` on Events (the warnings above). RBAC source of truth is the
kubebuilder markers in `internal/controller/package_controller.go`;
`make manifests` regenerates `config/rbac/role.yaml`, and
`chart/templates/rbac.yaml` mirrors it.

## Status at a glance

```console
$ kubectl get packages -A
NAMESPACE     NAME         READY   REASON             AGE
example-app   example-app  True    ResourcesApplied   5m
broken-app    broken-app   False   GenerationFailed   1m

$ kubectl -n broken-app get package broken-app -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}'
routes.inbound.web: gateways[] must be non-empty when enabled
```

See [Troubleshooting](troubleshooting.md) for what each failure reason
means and how to fix it.

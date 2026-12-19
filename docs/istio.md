# Istio and ambient mode

Everything under `spec.istio`. Nothing is emitted unless
`istio.enabled: true`.

## PeerAuthentication

Always emitted when istio is enabled:

```yaml
istio:
  enabled: true
  mtls:
    mode: STRICT      # STRICT (default) | PERMISSIVE | DISABLE | UNSET
```

→ `PeerAuthentication/default-peer-auth` with `spec.mtls.mode` set
accordingly. (`UNSET` is an operator extension; bb-common's schema stops at
DISABLE.)

## Sidecar

```yaml
istio:
  enabled: true
  sidecar:
    enabled: true
    outboundTrafficPolicyMode: REGISTRY_ONLY   # default; or ALLOW_ANY
```

→ `Sidecar/sidecar`, namespace-wide (no workloadSelector), setting
`spec.outboundTrafficPolicy.mode`. `REGISTRY_ONLY` is the locked-down mode —
sidecars may only reach services in the mesh registry, which is why routes
also emit ServiceEntries (see [Routes](routes.md)).

!!! note "Suppressed under ambient"
    When `istio.ambient.enabled: true` there are no sidecars to configure,
    so the resource is not emitted even if `sidecar.enabled: true`.

## Ambient mode

```yaml
istio:
  enabled: true
  ambient:
    enabled: true
```

`istio.ambient.enabled: true` is one switch with several effects, matching
bb-common's effective-values logic:

| Effect | Where |
|---|---|
| `Sidecar` resource suppressed | this page |
| AuthorizationPolicy emission force-enabled | [Authorization policies](authorization-policies.md) |
| AP generation from netpol shorthand force-enabled | [Authorization policies](authorization-policies.md#2-generated-from-networkpolicy-shorthand) |
| HBONE port 15008 injection force-enabled | [Network policies](network-policies.md#hbone-port-injection-ambient) |
| `default-egress-allow-istiod` suppressed | [Network policies](network-policies.md#default-policies) |
| `default-ingress-allow-prometheus-to-istio-sidecar` suppressed | [Network policies](network-policies.md#default-policies) |
| `default-ingress-allow-ambient-kubelet` emitted | [Network policies](network-policies.md#default-policies) |

## Custom ServiceEntries

```yaml
istio:
  enabled: true
  serviceEntries:
    custom:
      - name: external-db
        labels:
          tier: data
        spec:
          hosts:
            - db.example.com
          location: MESH_EXTERNAL
          resolution: DNS
          ports:
            - number: 5432
              name: tcp-postgres
              protocol: TCP
```

The spec is passed through to a `ServiceEntry` verbatim (JSON round-tripped
into the Istio proto, so invalid fields fail the reconcile rather than
applying garbage).

## Custom AuthorizationPolicies

Two forms, both under `istio.authorizationPolicies` — see
[Authorization policies](authorization-policies.md#4-custom-policies).

## prependReleaseName

`istio.prependReleaseName: true` prefixes this section's resource names with
the Package name (`myapp-default-peer-auth`, `myapp-sidecar`). The
`networkPolicies` and `routes` sections each have their own independent flag,
matching bb-common.

!!! tip
    Set it when more than one Package shares a namespace; otherwise their
    identically named resources overwrite each other.

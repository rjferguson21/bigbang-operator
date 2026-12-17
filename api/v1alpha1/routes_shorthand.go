package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Routes configures inbound and outbound Istio routing.
type Routes struct {
	// +optional
	Defaults *RouteDefaults `json:"defaults,omitempty"`
	// +optional
	Inbound RoutesInbound `json:"inbound,omitempty"`
	// +optional
	Outbound RoutesOutbound `json:"outbound,omitempty"`
	// +optional
	PrependReleaseName bool `json:"prependReleaseName,omitempty"`
}

// RouteDefaults supplies fallback fields for routes that omit them.
type RouteDefaults struct {
	// +optional
	Inbound *InboundRouteDefaults `json:"inbound,omitempty"`
	// +optional
	Outbound *OutboundRouteDefaults `json:"outbound,omitempty"`
}

// OutboundRouteDefaults configures the egress waypoint binding.
type OutboundRouteDefaults struct {
	// EgressGateway in the operator's global config names the cluster's
	// single `<namespace>/<name>` egress waypoint; ambient Packages bind
	// their outbound routes to it. On a Package, `false` opts every route
	// out; a string is accepted only when it names the global waypoint.
	// +optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	EgressGateway *apiextensionsv1.JSON `json:"egressGateway,omitempty"`
}

// InboundRouteDefaults configures the fallback ingress gateway list.
type InboundRouteDefaults struct {
	// Gateways replaces the global list, including when explicitly empty.
	// +optional
	Gateways []string `json:"gateways"`
}

// InboundRoute is the typed view of one entry under `routes.inbound.<name>`.
// The generator decodes the RoutesInbound map values (apiextensionsv1.JSON,
// because the schema uses patternProperties) into this struct at render
// time. Fields mirror plan/routes.md and bb-common's
// templates/routes/inbound.
//
// NOTE: kubebuilder:validation markers on this struct don't surface in the
// CRD — the `routes.inbound` field uses x-kubernetes-preserve-unknown-fields,
// so the apiserver sees an opaque map. Validation happens at reconcile time
// when the operator decodes into this type.
type InboundRoute struct {
	// Enabled lets a route be retained in spec but skipped from rendering.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Gateways are `<namespace>/<gateway-name>` strings, attached to the
	// generated VirtualService.
	Gateways []string `json:"gateways,omitempty"`

	// Hosts are the VirtualService hostnames.
	Hosts []string `json:"hosts,omitempty"`

	// Service is the in-cluster destination (Service name or FQDN).
	Service string `json:"service,omitempty"`

	// Port is the destination port — int or string (named port).
	Port *intstr.IntOrString `json:"port,omitempty"`

	// ContainerPort overrides the upstream container port; defaults to Port.
	// +optional
	ContainerPort *intstr.IntOrString `json:"containerPort,omitempty"`

	// Selector is the pod label selector for the generated NetworkPolicy /
	// AuthorizationPolicy.
	// +optional
	Selector map[string]string `json:"selector,omitempty"`

	// Http is an optional array of Istio HTTPRoute objects merged directly
	// into the VirtualService's spec.http. When set, it overrides the
	// simple single-destination default the operator would otherwise emit
	// — use it for match/rewrite/retries/fault-injection. Each entry is
	// passed through as raw JSON and validated by Istio at apply time.
	// +optional
	Http []apiextensionsv1.JSON `json:"http,omitempty"`

	// Passthrough enables TLS passthrough through the gateway: the
	// VirtualService emits a `spec.tls` rule with an SNI match (the
	// route's hosts) on the configured gateway port (default 8443),
	// routing untouched TLS to the backing service. `http[]` is ignored
	// when passthrough is on — matches bb-common's mutual-exclusion.
	// +optional
	Passthrough *RoutePassthrough `json:"passthrough,omitempty"`

	// Resolution is the DNS resolution mode of the companion ServiceEntry.
	// One of DNS, STATIC, DNS_ROUND_ROBIN, DYNAMIC_DNS, NONE. Default DNS.
	// +optional
	Resolution string `json:"resolution,omitempty"`

	// Labels / Annotations are applied to every resource the route emits.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// RoutePassthrough configures TLS passthrough on an inbound route.
type RoutePassthrough struct {
	// Enabled toggles the passthrough rendering path.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// GatewayPort is the listener port the gateway exposes for passthrough
	// traffic (typically 8443). Defaults to 8443 when omitted.
	// +optional
	GatewayPort *int `json:"gatewayPort,omitempty"`
}

// OutboundRoute is the typed view of one entry under `routes.outbound.<name>`.
// The generator emits one ServiceEntry per outbound route, plus an
// AuthorizationPolicy and waypoint NetworkPolicy when bound to an egress
// waypoint.
type OutboundRoute struct {
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Hosts are the external hostnames the ServiceEntry registers.
	Hosts []string `json:"hosts,omitempty"`

	// Location is MESH_EXTERNAL (default) or MESH_INTERNAL.
	// +optional
	Location string `json:"location,omitempty"`

	// Resolution mirrors InboundRoute.Resolution. Default DNS.
	// +optional
	Resolution string `json:"resolution,omitempty"`

	// Ports describe the ServiceEntry's exposed ports.
	// +optional
	Ports []OutboundRoutePort `json:"ports,omitempty"`

	// ExportTo sets the ServiceEntry's visibility. Unset leaves Istio's
	// default (all namespaces).
	// +optional
	ExportTo []string `json:"exportTo,omitempty"`

	// EgressGateway `false` sends the route direct instead of through the
	// cluster's egress waypoint. A string is accepted only when it names the
	// global waypoint (bb-common values compatibility). Unset inherits
	// routes.defaults.outbound.egressGateway, then the global waypoint.
	// +optional
	EgressGateway *apiextensionsv1.JSON `json:"egressGateway,omitempty"`

	// From lists the Istio sources (AuthorizationPolicy rule.from entries)
	// the waypoint admits for this route. Defaults to the Package namespace.
	// Ignored when the route has no egress waypoint.
	// +optional
	From []apiextensionsv1.JSON `json:"from,omitempty"`

	// +optional
	Metadata *RouteMetadata `json:"metadata,omitempty"`
}

// OutboundRoutePort is one entry in OutboundRoute.Ports.
type OutboundRoutePort struct {
	Number   uint32 `json:"number"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
}

// RouteMetadata holds labels/annotations attached to a route's emitted
// resources.
type RouteMetadata struct {
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

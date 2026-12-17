package generator

import (
	"encoding/json"
	"fmt"
	"strings"

	istionetv1alpha3 "istio.io/api/networking/v1alpha3"
	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
)

// generateRoutes renders the Istio routing resources for the package.
//
// Per inbound route the operator emits a VirtualService, a paired
// ServiceEntry, and (when networkPolicies.enabled) a gateway-permitting
// NetworkPolicy. Per outbound route it emits a ServiceEntry; routes bound to
// an egress waypoint also get the waypoint-enforced AuthorizationPolicy and
// (when networkPolicies.enabled) one HBONE NetworkPolicy per waypoint.
// Inbound per-route AuthorizationPolicies are emitted by
// generateAuthzFromRoutes, gated on istio.authorizationPolicies.enabled.
func generateRoutes(pkg *bbv1alpha1.Package, spec *bbv1alpha1.Routes, inbound []resolvedInbound, outbound []resolvedOutbound) ([]client.Object, error) {
	if spec == nil {
		return nil, nil
	}
	netpolsEnabled := pkg.Spec.NetworkPolicies != nil && pkg.Spec.NetworkPolicies.Enabled

	var out []client.Object
	prepend := spec.PrependReleaseName

	for _, resolved := range inbound {
		name, route := resolved.name, resolved.route
		vs, err := buildVirtualService(pkg, prepend, name, route)
		if err != nil {
			return nil, err
		}
		out = append(out, vs)
		out = append(out, buildInboundServiceEntry(pkg, prepend, name, route))
		if netpolsEnabled {
			out = append(out, buildInboundNetpols(pkg, prepend, route, resolved.gateways)...)
		}
	}

	var waypoints []string
	seenWaypoint := map[string]bool{}
	for _, resolved := range outbound {
		se := buildOutboundServiceEntry(pkg, prepend, resolved)
		out = append(out, se)
		if resolved.waypointName == "" {
			continue
		}
		ap, err := buildOutboundAuthz(pkg, se.GetName(), resolved.route)
		if err != nil {
			return nil, fmt.Errorf("routes.outbound.%s: %w", resolved.name, err)
		}
		out = append(out, ap)
		ref := resolved.waypointNS + "/" + resolved.waypointName
		if !seenWaypoint[ref] {
			seenWaypoint[ref] = true
			waypoints = append(waypoints, ref)
		}
	}
	if netpolsEnabled {
		for _, ref := range waypoints {
			ns, name, _ := splitGateway(ref)
			out = append(out, buildWaypointNetpol(pkg, prepend, ns, name))
		}
	}

	return out, nil
}

// validateInbound checks fields the CRD schema can't validate
// (routes.inbound is x-kubernetes-preserve-unknown-fields, so apiserver
// validation is bypassed). Errors here surface as the Package's Ready=False
// reason "GenerationFailed".
func validateInbound(name string, r *bbv1alpha1.InboundRoute) error {
	if len(r.Gateways) == 0 {
		return fmt.Errorf("routes.inbound.%s: gateways[] must be non-empty when enabled", name)
	}
	for _, gw := range r.Gateways {
		if _, _, ok := splitGateway(gw); !ok {
			return fmt.Errorf("routes.inbound.%s: gateway %q must be <namespace>/<name>", name, gw)
		}
	}
	if r.Service == "" {
		return fmt.Errorf("routes.inbound.%s: service is required when enabled", name)
	}
	if r.Port == nil {
		return fmt.Errorf("routes.inbound.%s: port is required when enabled", name)
	}
	return nil
}

func validateOutbound(name string, r *bbv1alpha1.OutboundRoute) error {
	if len(r.Hosts) == 0 {
		return fmt.Errorf("routes.outbound.%s: hosts[] must be non-empty when enabled", name)
	}
	return nil
}

func decodeInbound(j any) (*bbv1alpha1.InboundRoute, error) {
	b, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	var r bbv1alpha1.InboundRoute
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func decodeOutbound(j any) (*bbv1alpha1.OutboundRoute, error) {
	b, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	var r bbv1alpha1.OutboundRoute
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func buildVirtualService(pkg *bbv1alpha1.Package, prepend bool, name string, r *bbv1alpha1.InboundRoute) (client.Object, error) {
	vs := &istionetv1.VirtualService{
		ObjectMeta: metav1.ObjectMeta{
			Name:        prependName(prepend, pkg.Name, name),
			Labels:      mergeMaps(r.Labels, nil),
			Annotations: mergeMaps(r.Annotations, nil),
		},
		Spec: istionetv1alpha3.VirtualService{
			Hosts:    r.Hosts,
			Gateways: r.Gateways,
		},
	}

	// passthrough.enabled mutually excludes spec.http (matches bb-common).
	if r.Passthrough != nil && r.Passthrough.Enabled {
		gwPort := uint32(8443)
		if r.Passthrough.GatewayPort != nil {
			gwPort = uint32(*r.Passthrough.GatewayPort)
		}
		dest := &istionetv1alpha3.Destination{Host: r.Service}
		if r.Port != nil {
			dest.Port = &istionetv1alpha3.PortSelector{Number: portNumber(r.Port)}
		}
		vs.Spec.Tls = []*istionetv1alpha3.TLSRoute{{
			Match: []*istionetv1alpha3.TLSMatchAttributes{{
				Port:     gwPort,
				SniHosts: r.Hosts,
			}},
			Route: []*istionetv1alpha3.RouteDestination{{Destination: dest}},
		}}
		return vs, nil
	}

	httpRoutes, err := buildHTTPRoutes(r)
	if err != nil {
		return nil, fmt.Errorf("routes.inbound.%s.http: %w", name, err)
	}
	vs.Spec.Http = httpRoutes
	return vs, nil
}

// buildHTTPRoutes returns the spec.http slice. When the user supplies
// `route.http`, each raw HTTPRoute entry is JSON-round-tripped into the
// istio proto type (so SSA marshals it correctly). Otherwise the operator
// emits the single-destination default that mirrors bb-common.
func buildHTTPRoutes(r *bbv1alpha1.InboundRoute) ([]*istionetv1alpha3.HTTPRoute, error) {
	if len(r.Http) > 0 {
		out := make([]*istionetv1alpha3.HTTPRoute, 0, len(r.Http))
		for i, raw := range r.Http {
			hr := &istionetv1alpha3.HTTPRoute{}
			if err := json.Unmarshal(raw.Raw, hr); err != nil {
				return nil, fmt.Errorf("http[%d]: %w", i, err)
			}
			out = append(out, hr)
		}
		return out, nil
	}
	dest := &istionetv1alpha3.Destination{Host: r.Service}
	if p := inboundWorkloadPort(r); p != nil {
		dest.Port = &istionetv1alpha3.PortSelector{Number: portNumber(p)}
	}
	return []*istionetv1alpha3.HTTPRoute{{
		Route: []*istionetv1alpha3.HTTPRouteDestination{{Destination: dest}},
	}}, nil
}

// buildInboundServiceEntry registers the route's public hostname so that
// REGISTRY_ONLY workloads can reach it through the ingress gateway. Matches
// bb-common: MESH_EXTERNAL over HTTPS/443 (gateway-facing, not the app
// port), with resolution NONE inferred for wildcard hosts since Istio
// rejects DNS resolution for them.
func buildInboundServiceEntry(pkg *bbv1alpha1.Package, prepend bool, name string, r *bbv1alpha1.InboundRoute) client.Object {
	resolution := r.Resolution
	if resolution == "" && hasWildcardHost(r.Hosts) {
		resolution = "NONE"
	}
	return &istionetv1.ServiceEntry{
		ObjectMeta: metav1.ObjectMeta{
			Name:        prependName(prepend, pkg.Name, name+"-internal"),
			Labels:      mergeMaps(r.Labels, nil),
			Annotations: mergeMaps(r.Annotations, nil),
		},
		Spec: istionetv1alpha3.ServiceEntry{
			Hosts:      r.Hosts,
			Location:   istionetv1alpha3.ServiceEntry_MESH_EXTERNAL,
			Resolution: parseResolution(resolution),
			Ports: []*istionetv1alpha3.ServicePort{{
				Number:   443,
				Name:     "https",
				Protocol: "HTTPS",
			}},
		},
	}
}

func hasWildcardHost(hosts []string) bool {
	for _, h := range hosts {
		if strings.Contains(h, "*") {
			return true
		}
	}
	return false
}

// inboundWorkloadPort is the port gateway traffic actually reaches the pod
// on: containerPort when set, falling back to the service port. bb-common
// uses the same precedence for the route's NetworkPolicy and VirtualService
// destination.
func inboundWorkloadPort(r *bbv1alpha1.InboundRoute) *intstr.IntOrString {
	if r.ContainerPort != nil {
		return r.ContainerPort
	}
	return r.Port
}

func buildInboundNetpols(pkg *bbv1alpha1.Package, prepend bool, r *bbv1alpha1.InboundRoute, gateways []resolvedGateway) []client.Object {
	out := make([]client.Object, 0, len(r.Gateways))
	for _, gw := range gateways {
		gwNS, gwName := gw.namespace, gw.name
		port := intstr.FromInt(int(portNumber(inboundWorkloadPort(r))))
		tcp := corev1.ProtocolTCP
		out = append(out, &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name: prependName(prepend, pkg.Name, fmt.Sprintf("allow-ingress-to-%s-%d-from-ns-%s-pod-%s",
					serviceLeaf(r.Service), portNumber(inboundWorkloadPort(r)), gwNS, gwName)),
				Labels:      mergeMaps(r.Labels, map[string]string{LabelNetpolSource: LabelNetpolSourceValue, "network-policies.bigbang.dev/direction": "ingress"}),
				Annotations: mergeMaps(r.Annotations, nil),
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: r.Selector},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{
					From: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"kubernetes.io/metadata.name": gwNS},
						},
						PodSelector: gw.definition.PodSelector.DeepCopy(),
					}},
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
				}},
			},
		})
	}
	return out
}

// outboundPorts returns the route's ports, defaulting to bb-common's single
// 443 entry — note Protocol is HTTPS (the L7 name), not TLS. Istio accepts
// both but HTTPS is what bb-common ships.
func outboundPorts(r *bbv1alpha1.OutboundRoute) []bbv1alpha1.OutboundRoutePort {
	if len(r.Ports) == 0 {
		return []bbv1alpha1.OutboundRoutePort{{Number: 443, Name: "https", Protocol: "HTTPS"}}
	}
	return r.Ports
}

func buildOutboundServiceEntry(pkg *bbv1alpha1.Package, prepend bool, resolved resolvedOutbound) client.Object {
	name, r := resolved.name, resolved.route
	ports := outboundPorts(r)
	sePorts := make([]*istionetv1alpha3.ServicePort, 0, len(ports))
	for _, p := range ports {
		sePorts = append(sePorts, &istionetv1alpha3.ServicePort{
			Number:   p.Number,
			Name:     p.Name,
			Protocol: p.Protocol,
		})
	}

	var labels, annotations map[string]string
	if r.Metadata != nil {
		labels = r.Metadata.Labels
		annotations = r.Metadata.Annotations
	}
	// ztunnel tunnels traffic for these hosts to the waypoint over HBONE.
	var waypointLabels map[string]string
	if resolved.waypointName != "" {
		waypointLabels = map[string]string{
			labelUseWaypoint:          resolved.waypointName,
			labelUseWaypointNamespace: resolved.waypointNS,
		}
	}

	loc := parseLocation(r.Location)
	// Match bb-common's suffix-by-location naming.
	suffix := "-external"
	if loc == istionetv1alpha3.ServiceEntry_MESH_INTERNAL {
		suffix = "-internal"
	}

	return &istionetv1.ServiceEntry{
		ObjectMeta: metav1.ObjectMeta{
			Name:        prependName(prepend, pkg.Name, name+suffix),
			Labels:      mergeMaps(labels, waypointLabels),
			Annotations: mergeMaps(annotations, nil),
		},
		Spec: istionetv1alpha3.ServiceEntry{
			Hosts:      r.Hosts,
			ExportTo:   r.ExportTo,
			Location:   loc,
			Resolution: parseResolution(r.Resolution),
			Ports:      sePorts,
		},
	}
}

func parseLocation(s string) istionetv1alpha3.ServiceEntry_Location {
	switch strings.ToUpper(s) {
	case "MESH_INTERNAL":
		return istionetv1alpha3.ServiceEntry_MESH_INTERNAL
	default:
		return istionetv1alpha3.ServiceEntry_MESH_EXTERNAL
	}
}

func parseResolution(s string) istionetv1alpha3.ServiceEntry_Resolution {
	switch strings.ToUpper(s) {
	case "STATIC":
		return istionetv1alpha3.ServiceEntry_STATIC
	case "DNS_ROUND_ROBIN":
		return istionetv1alpha3.ServiceEntry_DNS_ROUND_ROBIN
	case "NONE":
		return istionetv1alpha3.ServiceEntry_NONE
	default:
		return istionetv1alpha3.ServiceEntry_DNS
	}
}

func portNumber(p *intstr.IntOrString) uint32 {
	if p == nil {
		return 0
	}
	if p.Type == intstr.Int {
		return uint32(p.IntValue())
	}
	// Named ports aren't valid on ServiceEntry/Destination — caller is
	// expected to supply numeric. Returning 0 surfaces the problem
	// loudly rather than guessing.
	return 0
}

func splitGateway(s string) (ns, name string, ok bool) {
	i := strings.Index(s, "/")
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	ns, name = s[:i], s[i+1:]
	if len(validation.IsDNS1123Label(ns)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return "", "", false
	}
	return ns, name, true
}

// serviceLeaf strips the FQDN tail from a service value so it works in
// netpol names: "logging-loki-gateway.logging.svc.cluster.local" -> "logging-loki-gateway".
func serviceLeaf(s string) string {
	if i := strings.Index(s, "."); i > 0 {
		return s[:i]
	}
	return s
}

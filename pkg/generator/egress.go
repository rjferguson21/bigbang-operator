package generator

import (
	"encoding/json"
	"fmt"
	"strconv"

	istiosecv1beta1 "istio.io/api/security/v1beta1"
	istiotypev1beta1 "istio.io/api/type/v1beta1"
	istiosecv1 "istio.io/client-go/pkg/apis/security/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
)

const (
	labelUseWaypoint          = "istio.io/use-waypoint"
	labelUseWaypointNamespace = "istio.io/use-waypoint-namespace"
	labelGatewayName          = "gateway.networking.k8s.io/gateway-name"
)

type resolvedOutbound struct {
	name  string
	route *bbv1alpha1.OutboundRoute
	// waypointNS/waypointName are empty when the route egresses directly.
	waypointNS, waypointName string
}

// parseEgressGateway decodes an egressGateway value: a `<namespace>/<name>`
// string or `false`. set reports whether the key was present at all, so an
// explicit `false` stops inheritance. Mirrors bb-common's
// routes.outbound.egress-gateway helper.
func parseEgressGateway(raw *apiextensionsv1.JSON) (ref string, set bool, err error) {
	if raw == nil || len(raw.Raw) == 0 {
		return "", false, nil
	}
	var v any
	if err := json.Unmarshal(raw.Raw, &v); err != nil {
		return "", true, err
	}
	switch t := v.(type) {
	case nil:
		return "", false, nil
	case bool:
		if t {
			return "", true, fmt.Errorf(`egressGateway must be "<namespace>/<name>" or false, got: true`)
		}
		return "", true, nil
	case string:
		if t == "" {
			return "", true, nil
		}
		if _, _, ok := splitGateway(t); !ok {
			return "", true, fmt.Errorf("egressGateway %q must be <namespace>/<name>", t)
		}
		return t, true, nil
	default:
		return "", true, fmt.Errorf(`egressGateway must be "<namespace>/<name>" or false, got: %s`, raw.Raw)
	}
}

func defaultEgressGateway(defaults *bbv1alpha1.RouteDefaults) *apiextensionsv1.JSON {
	if defaults == nil || defaults.Outbound == nil {
		return nil
	}
	return defaults.Outbound.EgressGateway
}

// resolveOutboundRoutes decodes the enabled outbound routes and resolves
// each one's egress waypoint: route, then Package defaults, then the global
// default. The first level that sets the key wins, including `false`.
func resolveOutboundRoutes(in Input) ([]resolvedOutbound, error) {
	spec := in.Package.Spec.Routes
	if spec == nil {
		return nil, nil
	}
	var out []resolvedOutbound
	for _, name := range sortedKeys(spec.Outbound) {
		route, err := decodeOutbound(spec.Outbound[name])
		if err != nil {
			return nil, fmt.Errorf("routes.outbound.%s: %w", name, err)
		}
		if !route.Enabled {
			continue
		}
		if err := validateOutbound(name, route); err != nil {
			return nil, err
		}
		ref, set, err := parseEgressGateway(route.EgressGateway)
		if err != nil {
			return nil, fmt.Errorf("routes.outbound.%s: %w", name, err)
		}
		if !set {
			ref, set, err = parseEgressGateway(defaultEgressGateway(spec.Defaults))
			if err != nil {
				return nil, fmt.Errorf("routes.defaults.outbound: %w", err)
			}
		}
		if !set {
			if in.SharedIngressConfigError != nil {
				return nil, fmt.Errorf("routes.outbound.%s: global config unreadable: %w", name, in.SharedIngressConfigError)
			}
			if in.SharedIngressConfig != nil {
				ref, _, err = parseEgressGateway(defaultEgressGateway(in.SharedIngressConfig.Routes.Defaults))
				if err != nil {
					return nil, fmt.Errorf("global routes.defaults.outbound: %w", err)
				}
			}
		}
		resolved := resolvedOutbound{name: name, route: route}
		if ref != "" {
			resolved.waypointNS, resolved.waypointName, _ = splitGateway(ref)
		}
		out = append(out, resolved)
	}
	return out, nil
}

// buildOutboundAuthz admits the route's traffic at its egress waypoint,
// whose baseline is default-deny. targetRefs scopes enforcement to the
// route's ServiceEntry. Matches bb-common's routes.outbound.authz.
func buildOutboundAuthz(pkg *bbv1alpha1.Package, seName string, r *bbv1alpha1.OutboundRoute) (*istiosecv1.AuthorizationPolicy, error) {
	from := []*istiosecv1beta1.Rule_From{{
		Source: &istiosecv1beta1.Source{Namespaces: []string{pkg.Namespace}},
	}}
	if len(r.From) > 0 {
		from = make([]*istiosecv1beta1.Rule_From, 0, len(r.From))
		for i, raw := range r.From {
			f := &istiosecv1beta1.Rule_From{}
			if err := json.Unmarshal(raw.Raw, f); err != nil {
				return nil, fmt.Errorf("from[%d]: %w", i, err)
			}
			from = append(from, f)
		}
	}
	ports := make([]string, 0, len(outboundPorts(r)))
	for _, p := range outboundPorts(r) {
		ports = append(ports, strconv.FormatUint(uint64(p.Number), 10))
	}

	var labels, annotations map[string]string
	if r.Metadata != nil {
		labels = r.Metadata.Labels
		annotations = r.Metadata.Annotations
	}
	return &istiosecv1.AuthorizationPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:        seName + "-egress",
			Labels:      mergeMaps(labels, nil),
			Annotations: mergeMaps(annotations, nil),
		},
		Spec: istiosecv1beta1.AuthorizationPolicy{
			TargetRefs: []*istiotypev1beta1.PolicyTargetReference{{
				Group: "networking.istio.io",
				Kind:  "ServiceEntry",
				Name:  seName,
			}},
			Action: istiosecv1beta1.AuthorizationPolicy_ALLOW,
			Rules: []*istiosecv1beta1.Rule{{
				From: from,
				To:   []*istiosecv1beta1.Rule_To{{Operation: &istiosecv1beta1.Operation{Ports: ports}}},
			}},
		},
	}, nil
}

// buildWaypointNetpol allows HBONE egress from the namespace to the
// waypoint's pods. Emitted once per distinct waypoint, not per route.
func buildWaypointNetpol(pkg *bbv1alpha1.Package, prepend bool, ns, name string) client.Object {
	tcp := corev1.ProtocolTCP
	port := intstr.FromInt(hbonePort)
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:   prependName(prepend, pkg.Name, fmt.Sprintf("allow-egress-to-%s-%s", ns, name)),
			Labels: map[string]string{LabelNetpolSource: LabelNetpolSourceValue, "network-policies.bigbang.dev/direction": "egress"},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{labelGatewayName: name},
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
			}},
		},
	}
}

// boundOutboundRoutes lists enabled outbound routes bound to a waypoint by
// the route or Package defaults. The global default is not consulted: it is
// the cluster owner's responsibility to set it only in ambient clusters.
func boundOutboundRoutes(pkg *bbv1alpha1.Package) []string {
	in := Input{Package: pkg}
	resolved, err := resolveOutboundRoutes(in)
	if err != nil {
		return nil
	}
	var out []string
	for _, r := range resolved {
		if r.waypointName != "" {
			out = append(out, r.name)
		}
	}
	return out
}

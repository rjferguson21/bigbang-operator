package generator

import (
	"fmt"
	"sort"
	"strings"

	istionetv1alpha3 "istio.io/api/networking/v1alpha3"
	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
)

const (
	// LabelEgress marks the cluster-wide objects PlanSharedEgress renders;
	// they have no owning Package, so the egress reconciler prunes by it.
	LabelEgress      = "bigbang.dev/egress"
	LabelEgressValue = "shared"
	// AnnotationEgressPackage names the `<namespace>/<name>` Package a
	// shared AuthorizationPolicy admits traffic for.
	AnnotationEgressPackage = "bigbang.dev/egress-package"

	// maxTargetRefs is Istio's limit on AuthorizationPolicy targetRefs.
	maxTargetRefs = 16
)

// SharedEgress is the cluster-wide rendering of every waypoint-bound
// outbound route.
type SharedEgress struct {
	Objects []client.Object
	// Errors holds, per Package, why its bound routes were left out.
	Errors map[types.NamespacedName]error
}

type sharedHost struct {
	location   istionetv1alpha3.ServiceEntry_Location
	resolution istionetv1alpha3.ServiceEntry_Resolution
	// protocols by port number
	ports map[uint32]string
	// owner is the first Package to route the host, named in conflicts.
	owner string
}

// PlanSharedEgress renders waypoint-bound outbound routes for all Packages at
// once. The waypoint programs one ServiceEntry per hostname, so per-Package
// ServiceEntries for the same host would shadow each other. Instead each host
// gets one ServiceEntry in the waypoint namespace with the union of the
// routes' ports, and each route gets its own AuthorizationPolicy next to it;
// Istio ORs ALLOW policies on the same target.
//
// Packages are merged oldest first. A Package whose routes disagree with an
// established host on location, resolution, or a port's protocol is left out
// entirely and reported in Errors. Packages whose own routes fail to resolve
// are skipped silently; their reconcile reports that.
//
// shared carries the global configuration; its Package field is ignored.
func PlanSharedEgress(pkgs []bbv1alpha1.Package, shared Input) (*SharedEgress, error) {
	plan := &SharedEgress{Errors: map[types.NamespacedName]error{}}
	ref := shared.SharedIngressConfig.EgressWaypoint()
	if ref == "" {
		return plan, nil
	}
	waypointNS, waypointName, _ := splitGateway(ref)

	ordered := make([]*bbv1alpha1.Package, 0, len(pkgs))
	for i := range pkgs {
		if pkgs[i].DeletionTimestamp.IsZero() {
			ordered = append(ordered, &pkgs[i])
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})

	hosts := map[string]*sharedHost{}
	var policies []client.Object
	for _, pkg := range ordered {
		in := shared
		in.Package = pkg
		routes, err := resolveOutboundRoutes(in)
		if err != nil {
			continue
		}
		var bound []resolvedOutbound
		for _, r := range routes {
			if r.waypointName != "" {
				bound = append(bound, r)
			}
		}
		if len(bound) == 0 {
			continue
		}
		key := types.NamespacedName{Namespace: pkg.Namespace, Name: pkg.Name}
		staged, err := mergeSharedHosts(hosts, key.String(), bound)
		if err != nil {
			plan.Errors[key] = err
			continue
		}
		aps, err := buildSharedAuthz(pkg, bound)
		if err != nil {
			plan.Errors[key] = err
			continue
		}
		for h, sh := range staged {
			hosts[h] = sh
		}
		policies = append(policies, aps...)
	}

	for _, h := range sortedKeys(hosts) {
		plan.Objects = append(plan.Objects, buildSharedServiceEntry(h, hosts[h], waypointNS, waypointName))
	}
	plan.Objects = append(plan.Objects, policies...)
	for _, o := range plan.Objects {
		o.SetNamespace(waypointNS)
		labels := o.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[LabelManagedBy] = FieldManager
		labels[LabelEgress] = LabelEgressValue
		o.SetLabels(labels)
		if shared.Scheme != nil {
			if err := setGVK(shared.Scheme, o); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

// mergeSharedHosts returns updated copies of the hosts a Package's bound
// routes touch, or the first conflict with an established host.
func mergeSharedHosts(hosts map[string]*sharedHost, owner string, bound []resolvedOutbound) (map[string]*sharedHost, error) {
	staged := map[string]*sharedHost{}
	for _, r := range bound {
		loc := parseLocation(r.route.Location)
		res := parseResolution(r.route.Resolution)
		for _, h := range r.route.Hosts {
			sh, ok := staged[h]
			if !ok {
				if cur, exists := hosts[h]; exists {
					sh = &sharedHost{location: cur.location, resolution: cur.resolution, owner: cur.owner, ports: map[uint32]string{}}
					for n, p := range cur.ports {
						sh.ports[n] = p
					}
				} else {
					sh = &sharedHost{location: loc, resolution: res, owner: owner, ports: map[uint32]string{}}
				}
				staged[h] = sh
			}
			if sh.location != loc {
				return nil, fmt.Errorf("routes.outbound.%s: host %s location %s conflicts with %s routed by %s", r.name, h, loc, sh.location, sh.owner)
			}
			if sh.resolution != res {
				return nil, fmt.Errorf("routes.outbound.%s: host %s resolution %s conflicts with %s routed by %s", r.name, h, res, sh.resolution, sh.owner)
			}
			for _, p := range outboundPorts(r.route) {
				proto := strings.ToUpper(p.Protocol)
				if cur, ok := sh.ports[p.Number]; ok && cur != proto {
					return nil, fmt.Errorf("routes.outbound.%s: host %s port %d protocol %s conflicts with %s routed by %s", r.name, h, p.Number, proto, cur, sh.owner)
				}
				sh.ports[p.Number] = proto
			}
		}
	}
	return staged, nil
}

func buildSharedAuthz(pkg *bbv1alpha1.Package, bound []resolvedOutbound) ([]client.Object, error) {
	out := make([]client.Object, 0, len(bound))
	for _, r := range bound {
		if len(r.route.Hosts) > maxTargetRefs {
			return nil, fmt.Errorf("routes.outbound.%s: at most %d hosts can be routed through the egress waypoint, got %d", r.name, maxTargetRefs, len(r.route.Hosts))
		}
		targets := make([]string, 0, len(r.route.Hosts))
		for _, h := range r.route.Hosts {
			targets = append(targets, sharedServiceEntryName(h))
		}
		ap, err := buildOutboundAuthz(pkg, fmt.Sprintf("%s.%s.%s", pkg.Namespace, pkg.Name, r.name), targets, r.route)
		if err != nil {
			return nil, fmt.Errorf("routes.outbound.%s: %w", r.name, err)
		}
		ap.Annotations = mergeMaps(ap.Annotations, map[string]string{AnnotationEgressPackage: pkg.Namespace + "/" + pkg.Name})
		out = append(out, ap)
	}
	return out, nil
}

// sharedServiceEntryName is the host itself, already a DNS subdomain apart
// from a wildcard label.
func sharedServiceEntryName(host string) string {
	return strings.ReplaceAll(host, "*", "wildcard")
}

func buildSharedServiceEntry(host string, sh *sharedHost, waypointNS, waypointName string) client.Object {
	numbers := make([]uint32, 0, len(sh.ports))
	for n := range sh.ports {
		numbers = append(numbers, n)
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	ports := make([]*istionetv1alpha3.ServicePort, 0, len(numbers))
	for _, n := range numbers {
		ports = append(ports, &istionetv1alpha3.ServicePort{
			Number:   n,
			Name:     fmt.Sprintf("%s-%d", strings.ToLower(sh.ports[n]), n),
			Protocol: sh.ports[n],
		})
	}
	return &istionetv1.ServiceEntry{
		ObjectMeta: metav1.ObjectMeta{
			Name: sharedServiceEntryName(host),
			// ztunnel tunnels traffic for this host to the waypoint over HBONE.
			Labels: map[string]string{
				labelUseWaypoint:          waypointName,
				labelUseWaypointNamespace: waypointNS,
			},
		},
		Spec: istionetv1alpha3.ServiceEntry{
			Hosts:      []string{host},
			Location:   sh.location,
			Resolution: sh.resolution,
			Ports:      ports,
		},
	}
}

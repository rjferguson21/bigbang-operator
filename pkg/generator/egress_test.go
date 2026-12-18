package generator_test

import (
	"fmt"
	"strings"
	"testing"

	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	istiosecv1 "istio.io/client-go/pkg/apis/security/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
	"bigbang.dev/operator/pkg/generator"
)

func TestEgressGatewayResolution(t *testing.T) {
	shared, err := generator.ParseIngressConfig("defaults: {outbound: {egressGateway: istio-egress/egress-waypoint}}", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, istio, defaults, binding string
		shared                         *generator.IngressConfig
		want                           string
		wantErr                        string
	}{
		{name: "no global waypoint", want: ""},
		{name: "global waypoint", shared: shared, want: "istio-egress/egress-waypoint"},
		{name: "package false opts out", shared: shared, defaults: "defaults: {outbound: {egressGateway: false}}", want: ""},
		{name: "route false opts out", shared: shared, binding: "egressGateway: false", want: ""},
		{name: "route empty string opts out", shared: shared, binding: `egressGateway: ""`, want: ""},
		{name: "route overrides package opt-out", shared: shared, defaults: "defaults: {outbound: {egressGateway: false}}", binding: "egressGateway: istio-egress/egress-waypoint", want: "istio-egress/egress-waypoint"},
		{name: "matching string is accepted", shared: shared, binding: "egressGateway: istio-egress/egress-waypoint", want: "istio-egress/egress-waypoint"},
		{name: "non-ambient packages stay direct", istio: "istio: {enabled: true}", shared: shared, want: ""},
		{name: "other waypoint is rejected", shared: shared, binding: "egressGateway: other/waypoint", wantErr: `must be false or the global egress waypoint "istio-egress/egress-waypoint"`},
		{name: "other package default is rejected", shared: shared, defaults: "defaults: {outbound: {egressGateway: other/waypoint}}", wantErr: "must be false or the global egress waypoint"},
		{name: "string without global waypoint", binding: "egressGateway: istio-egress/egress-waypoint", wantErr: "no global egress waypoint is configured"},
		{name: "true is rejected", shared: shared, binding: "egressGateway: true", wantErr: "or false, got: true"},
		{name: "missing namespace", shared: shared, binding: "egressGateway: waypoint", wantErr: "must be <namespace>/<name>"},
		{name: "non-string", shared: shared, binding: "egressGateway: {ns: a}", wantErr: "or false"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			istio := tt.istio
			if istio == "" {
				istio = "istio: {enabled: true, ambient: {enabled: true}}"
			}
			var pkg bbv1alpha1.Package
			mustYAML(t, fmt.Sprintf(`metadata: {name: app, namespace: app}
spec:
  %s
  networkPolicies: {enabled: true}
  routes:
    %s
    outbound:
      ext:
        enabled: true
        hosts: [ext.example.com]
        %s
`, istio, tt.defaults, tt.binding), &pkg)
			objects, err := generator.Generate(generator.Input{Package: &pkg, Scheme: buildScheme(t), SharedIngressConfig: tt.shared})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			plan, err := generator.PlanSharedEgress([]bbv1alpha1.Package{pkg}, generator.Input{Scheme: buildScheme(t), SharedIngressConfig: tt.shared})
			if err != nil {
				t.Fatal(err)
			}
			assertEgressBinding(t, objects, plan, tt.want)
		})
	}
}

// assertEgressBinding checks where a single `ext` route landed: a local
// ServiceEntry when direct, or a shared ServiceEntry and policy bound to
// want plus the Package's HBONE NetworkPolicy.
func assertEgressBinding(t *testing.T, objects []client.Object, plan *generator.SharedEgress, want string) {
	t.Helper()
	var localSE *istionetv1.ServiceEntry
	var netpols int
	for _, o := range objects {
		switch obj := o.(type) {
		case *istionetv1.ServiceEntry:
			localSE = obj
		case *istiosecv1.AuthorizationPolicy:
			if obj.Name == "ext-external-egress" {
				t.Fatalf("per-Package waypoint AuthorizationPolicy %s", obj.Name)
			}
		case *networkingv1.NetworkPolicy:
			if strings.HasPrefix(obj.Name, "allow-egress-to-") {
				netpols++
			}
		}
	}
	if want == "" {
		if localSE == nil || localSE.Labels["istio.io/use-waypoint"] != "" {
			t.Fatalf("direct route: local ServiceEntry = %v", localSE)
		}
		if netpols != 0 || len(plan.Objects) != 0 {
			t.Fatalf("direct route: %d waypoint netpols, %d shared objects", netpols, len(plan.Objects))
		}
		return
	}
	if localSE != nil || netpols != 1 {
		t.Fatalf("bound route: local ServiceEntry %v, %d waypoint netpols", localSE, netpols)
	}
	var se *istionetv1.ServiceEntry
	var ap *istiosecv1.AuthorizationPolicy
	for _, o := range plan.Objects {
		switch obj := o.(type) {
		case *istionetv1.ServiceEntry:
			se = obj
		case *istiosecv1.AuthorizationPolicy:
			ap = obj
		}
	}
	if se == nil || ap == nil || len(plan.Objects) != 2 {
		t.Fatalf("shared objects = %v", plan.Objects)
	}
	if got := se.Namespace + "/" + se.Labels["istio.io/use-waypoint"]; got != want || se.Labels["istio.io/use-waypoint-namespace"] != se.Namespace {
		t.Fatalf("ServiceEntry %s/%s labels %v, want waypoint %s", se.Namespace, se.Name, se.Labels, want)
	}
	if ap.Name != "app.app.ext" || ap.Spec.TargetRefs[0].Name != "ext.example.com" {
		t.Fatalf("AuthorizationPolicy %s targets %v", ap.Name, ap.Spec.TargetRefs)
	}
}

func TestEgressWaypointGlobalConfigValidation(t *testing.T) {
	for _, routes := range []string{
		"defaults: {outbound: {egressGateway: waypoint}}",
		"defaults: {outbound: {egressGateway: true}}",
	} {
		if _, err := generator.ParseIngressConfig(routes, ""); err == nil || !strings.Contains(err.Error(), "routes.defaults.outbound") {
			t.Fatalf("%s: got %v", routes, err)
		}
	}
	cfg, err := generator.ParseIngressConfig("defaults: {outbound: {egressGateway: false}}", "")
	if err != nil || cfg.EgressWaypoint() != "" {
		t.Fatalf("false global: %v %q", err, cfg.EgressWaypoint())
	}
}

func TestEgressGatewayUnreadableGlobalConfig(t *testing.T) {
	var pkg bbv1alpha1.Package
	mustYAML(t, `spec:
  istio: {ambient: {enabled: true}}
  routes:
    outbound:
      ext: {enabled: true, hosts: [ext.example.com]}
`, &pkg)
	in := generator.Input{Package: &pkg, Scheme: buildScheme(t), SharedIngressConfigError: fmt.Errorf("malformed routes")}
	if _, err := generator.Generate(in); err == nil || !strings.Contains(err.Error(), "global config unreadable") {
		t.Fatalf("unreadable config: %v", err)
	}
	// An explicit opt-out doesn't depend on the global config.
	mustYAML(t, `spec:
  routes:
    outbound:
      ext: {enabled: true, hosts: [ext.example.com], egressGateway: false}
`, &pkg)
	if _, err := generator.Generate(in); err != nil {
		t.Fatalf("explicit opt-out: %v", err)
	}
}

func TestEgressGatewayAmbientWarning(t *testing.T) {
	var pkg bbv1alpha1.Package
	mustYAML(t, `spec:
  routes:
    defaults: {outbound: {egressGateway: istio-egress/egress-waypoint}}
    outbound:
      ext: {enabled: true, hosts: [ext.example.com]}
      direct: {enabled: true, hosts: [d.example.com], egressGateway: false}
`, &pkg)
	warnings := generator.Warnings(&pkg)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "routes.outbound ext configure egressGateway") {
		t.Fatalf("warnings = %v", warnings)
	}
	mustYAML(t, `spec: {istio: {ambient: {enabled: true}}}`, &pkg)
	if warnings := generator.Warnings(&pkg); len(warnings) != 0 {
		t.Fatalf("ambient warnings = %v", warnings)
	}
}

package generator_test

import (
	"fmt"
	"strings"
	"testing"

	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	istiosecv1 "istio.io/client-go/pkg/apis/security/v1"
	networkingv1 "k8s.io/api/networking/v1"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
	"bigbang.dev/operator/pkg/generator"
)

func TestEgressGatewayResolution(t *testing.T) {
	shared, err := generator.ParseIngressConfig("defaults: {outbound: {egressGateway: istio-egress/egress-waypoint}}", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, defaults, binding string
		shared                  *generator.IngressConfig
		want                    string
		wantErr                 string
	}{
		{name: "no binding anywhere", want: ""},
		{name: "global default", shared: shared, want: "istio-egress/egress-waypoint"},
		{name: "package overrides global", shared: shared, defaults: "defaults: {outbound: {egressGateway: pkg/waypoint}}", want: "pkg/waypoint"},
		{name: "package false opts out of global", shared: shared, defaults: "defaults: {outbound: {egressGateway: false}}", want: ""},
		{name: "route overrides package", defaults: "defaults: {outbound: {egressGateway: pkg/waypoint}}", binding: "egressGateway: route/waypoint", want: "route/waypoint"},
		{name: "route false opts out", shared: shared, binding: "egressGateway: false", want: ""},
		{name: "route empty string opts out", shared: shared, binding: `egressGateway: ""`, want: ""},
		{name: "true is rejected", binding: "egressGateway: true", wantErr: "or false, got: true"},
		{name: "missing namespace", binding: "egressGateway: waypoint", wantErr: "must be <namespace>/<name>"},
		{name: "non-string", binding: "egressGateway: {ns: a}", wantErr: "or false"},
		{name: "bad package default", defaults: "defaults: {outbound: {egressGateway: bad}}", wantErr: "routes.defaults.outbound"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var pkg bbv1alpha1.Package
			mustYAML(t, fmt.Sprintf(`metadata: {name: app, namespace: app}
spec:
  istio: {enabled: true, ambient: {enabled: true}}
  networkPolicies: {enabled: true}
  routes:
    %s
    outbound:
      ext:
        enabled: true
        hosts: [ext.example.com]
        %s
`, tt.defaults, tt.binding), &pkg)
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
			var se *istionetv1.ServiceEntry
			var aps, netpols int
			for _, o := range objects {
				switch obj := o.(type) {
				case *istionetv1.ServiceEntry:
					se = obj
				case *istiosecv1.AuthorizationPolicy:
					if obj.Name == "ext-external-egress" {
						aps++
					}
				case *networkingv1.NetworkPolicy:
					if strings.HasPrefix(obj.Name, "allow-egress-to-") {
						netpols++
					}
				}
			}
			if se == nil {
				t.Fatal("no ServiceEntry")
			}
			got := ""
			if wp := se.Labels["istio.io/use-waypoint"]; wp != "" {
				got = se.Labels["istio.io/use-waypoint-namespace"] + "/" + wp
			}
			if got != tt.want {
				t.Fatalf("binding = %q, want %q", got, tt.want)
			}
			wantBound := 0
			if tt.want != "" {
				wantBound = 1
			}
			if aps != wantBound || netpols != wantBound {
				t.Fatalf("got %d waypoint APs and %d netpols, want %d each", aps, netpols, wantBound)
			}
		})
	}
}

func TestEgressGatewayUnreadableGlobalConfig(t *testing.T) {
	var pkg bbv1alpha1.Package
	mustYAML(t, `spec:
  routes:
    outbound:
      ext: {enabled: true, hosts: [ext.example.com]}
`, &pkg)
	in := generator.Input{Package: &pkg, Scheme: buildScheme(t), SharedIngressConfigError: fmt.Errorf("malformed routes")}
	if _, err := generator.Generate(in); err == nil || !strings.Contains(err.Error(), "global config unreadable") {
		t.Fatalf("unreadable config: %v", err)
	}
	// An explicit binding (or opt-out) doesn't depend on the global config.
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

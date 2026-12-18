package generator_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
	"bigbang.dev/operator/pkg/generator"
)

func sharedEgressInput(t *testing.T) generator.Input {
	t.Helper()
	cfg, err := generator.ParseIngressConfig("defaults: {outbound: {egressGateway: istio-egress/egress-waypoint}}", "")
	if err != nil {
		t.Fatal(err)
	}
	return generator.Input{Scheme: buildScheme(t), SharedIngressConfig: cfg}
}

// egressPackage is an ambient Package created `age` minutes after the
// epoch, with the given routes.outbound YAML.
func egressPackage(t *testing.T, ns string, age int, outbound string) bbv1alpha1.Package {
	t.Helper()
	var pkg bbv1alpha1.Package
	mustYAML(t, fmt.Sprintf(`metadata: {name: %s, namespace: %s}
spec:
  istio: {enabled: true, ambient: {enabled: true}}
  routes:
    outbound:
%s`, ns, ns, indent(outbound, "      ")), &pkg)
	pkg.CreationTimestamp = metav1.Unix(int64(age*60), 0)
	return pkg
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestPlanSharedEgressGolden(t *testing.T) {
	pkgs := []bbv1alpha1.Package{
		egressPackage(t, "gitlab", 1, `
gitlab:
  enabled: true
  hosts: [gitlab.com, version.gitlab.com]
db:
  enabled: true
  hosts: [postgres.example.com]
  ports: [{number: 5432, name: tcp, protocol: TCP}]
`),
		// Same host: merged into gitlab's ServiceEntry with its extra port.
		egressPackage(t, "keycloak", 2, `
db:
  enabled: true
  hosts: [postgres.example.com]
  ports:
    - {number: 5432, name: postgres, protocol: tcp}
    - {number: 5433, name: replica, protocol: TCP}
  from:
    - source: {principals: [cluster.local/ns/keycloak/sa/keycloak]}
  metadata:
    labels: {team: sso}
`),
		// Opted out: rendered per Package, not here.
		egressPackage(t, "direct", 3, `
db:
  enabled: true
  egressGateway: false
  hosts: [postgres.example.com]
  ports: [{number: 5432, name: http, protocol: HTTP}]
`),
	}
	plan, err := generator.PlanSharedEgress(pkgs, sharedEgressInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Errors) != 0 {
		t.Fatalf("errors = %v", plan.Errors)
	}
	got := serializeObjects(t, plan.Objects)
	goldenPath := filepath.Join("testdata", "golden", "shared-egress.yaml")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden (run UPDATE_GOLDEN=1 to create): %v", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("output mismatch\n--- want ---\n%s\n--- got ---\n%s", want, got)
	}
}

func TestPlanSharedEgressConflicts(t *testing.T) {
	established := egressPackage(t, "first", 1, `
db:
  enabled: true
  hosts: [postgres.example.com]
  ports: [{number: 5432, name: tcp, protocol: TCP}]
`)
	for _, tt := range []struct {
		name, outbound, wantErr string
	}{
		{name: "port protocol", outbound: `
other: {enabled: true, hosts: [s3.example.com]}
db:
  enabled: true
  hosts: [postgres.example.com]
  ports: [{number: 5432, name: http, protocol: HTTP}]
`, wantErr: "routes.outbound.db: host postgres.example.com port 5432 protocol HTTP conflicts with TCP routed by first/first"},
		{name: "resolution", outbound: `
db:
  enabled: true
  hosts: [postgres.example.com]
  resolution: STATIC
  ports: [{number: 5432, name: tcp, protocol: TCP}]
`, wantErr: "resolution STATIC conflicts with DNS"},
		{name: "location", outbound: `
db:
  enabled: true
  hosts: [postgres.example.com]
  location: MESH_INTERNAL
  ports: [{number: 5432, name: tcp, protocol: TCP}]
`, wantErr: "location MESH_INTERNAL conflicts with MESH_EXTERNAL"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			second := egressPackage(t, "second", 2, tt.outbound)
			// Input order doesn't matter; the older Package wins.
			plan, err := generator.PlanSharedEgress([]bbv1alpha1.Package{second, established}, sharedEgressInput(t))
			if err != nil {
				t.Fatal(err)
			}
			got := plan.Errors[types.NamespacedName{Namespace: "second", Name: "second"}]
			if got == nil || !strings.Contains(got.Error(), tt.wantErr) || len(plan.Errors) != 1 {
				t.Fatalf("errors = %v, want %s", plan.Errors, tt.wantErr)
			}
			// The conflicting Package is left out entirely: only the
			// established ServiceEntry and policy remain.
			var names []string
			for _, o := range plan.Objects {
				names = append(names, o.GetName())
			}
			if strings.Join(names, ",") != "postgres.example.com,first.first.db" {
				t.Fatalf("objects = %v", names)
			}
		})
	}
}

func TestPlanSharedEgressSkips(t *testing.T) {
	route := "ext: {enabled: true, hosts: [ext.example.com]}\n"
	deleted := egressPackage(t, "deleted", 1, route)
	now := metav1.Now()
	deleted.DeletionTimestamp = &now
	sidecar := egressPackage(t, "sidecar", 1, route)
	sidecar.Spec.Istio.Ambient = nil
	invalid := egressPackage(t, "invalid", 1, "ext: {enabled: true, hosts: []}\n")
	tooMany := egressPackage(t, "many", 1, fmt.Sprintf("ext: {enabled: true, hosts: [%s]}\n",
		strings.TrimSuffix(strings.Repeat("a.example.com, ", 17), ", ")))

	plan, err := generator.PlanSharedEgress([]bbv1alpha1.Package{deleted, sidecar, invalid, tooMany}, sharedEgressInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Objects) != 0 {
		t.Fatalf("objects = %v", plan.Objects)
	}
	if err := plan.Errors[types.NamespacedName{Namespace: "many", Name: "many"}]; err == nil || !strings.Contains(err.Error(), "at most 16 hosts") || len(plan.Errors) != 1 {
		t.Fatalf("errors = %v", plan.Errors)
	}

	// No global waypoint: nothing is bound.
	plan, err = generator.PlanSharedEgress([]bbv1alpha1.Package{egressPackage(t, "app", 1, route)}, generator.Input{Scheme: buildScheme(t)})
	if err != nil || len(plan.Objects) != 0 {
		t.Fatalf("no waypoint: %v %v", plan.Objects, err)
	}
}

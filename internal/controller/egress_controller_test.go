/*
Copyright 2026 Big Bang.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package controller_test

import (
	"context"
	"fmt"
	"testing"

	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	istiosecv1 "istio.io/client-go/pkg/apis/security/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
)

const waypointNS = "istio-egress"

func egressPkg(name, outbound string) *bbv1alpha1.Package {
	return newPackage(name, name, func(p *bbv1alpha1.Package) {
		p.Spec.Istio = &bbv1alpha1.Istio{Enabled: true, Ambient: &bbv1alpha1.IstioAmbient{Enabled: true}}
		p.Spec.Routes = &bbv1alpha1.Routes{Outbound: bbv1alpha1.RoutesOutbound{"db": rawJSON(outbound)}}
	})
}

func packageCondition(t *testing.T, te *testEnv, name, condType string) (*metav1.Condition, error) {
	t.Helper()
	var got bbv1alpha1.Package
	if err := te.k8s.Get(context.Background(), types.NamespacedName{Namespace: name, Name: name}, &got); err != nil {
		return nil, err
	}
	for _, c := range got.Status.Conditions {
		if c.Type == condType {
			return &c, nil
		}
	}
	return nil, fmt.Errorf("%s: no %s condition", name, condType)
}

// TestReconcile_SharedEgress drives two Packages routing the same host
// through the egress waypoint, a third that conflicts with them, and the
// cleanup as they go away.
func TestReconcile_SharedEgress(t *testing.T) {
	te := startEnv(t)
	ctx := context.Background()
	for _, ns := range []string{globalConfigNS, waypointNS, "eg-a", "eg-b", "eg-c"} {
		te.ensureNamespace(t, ns)
	}
	mustCreate(t, te.k8s, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: globalConfigNS, Name: globalConfigName},
		Data:       map[string]string{"routes": "defaults: {outbound: {egressGateway: istio-egress/egress-waypoint}}"},
	})

	tcp := `{"enabled":true,"hosts":["postgres.example.com"],"ports":[{"number":5432,"name":"tcp","protocol":"TCP"}]}`
	mustCreate(t, te.k8s, egressPkg("eg-a", tcp))
	mustCreate(t, te.k8s, egressPkg("eg-b", `{"enabled":true,"hosts":["postgres.example.com"],"ports":[{"number":5433,"name":"tcp","protocol":"TCP"}]}`))

	sharedSE := types.NamespacedName{Namespace: waypointNS, Name: "postgres.example.com"}
	waitFor(t, func() error {
		var se istionetv1.ServiceEntry
		if err := te.k8s.Get(ctx, sharedSE, &se); err != nil {
			return err
		}
		if n := len(se.Spec.Ports); n != 2 {
			return fmt.Errorf("shared ServiceEntry has %d ports, want 2", n)
		}
		for _, name := range []string{"eg-a.eg-a.db", "eg-b.eg-b.db"} {
			var ap istiosecv1.AuthorizationPolicy
			if err := te.k8s.Get(ctx, types.NamespacedName{Namespace: waypointNS, Name: name}, &ap); err != nil {
				return err
			}
		}
		return nil
	})
	var local istionetv1.ServiceEntryList
	if err := te.k8s.List(ctx, &local, client.InNamespace("eg-a")); err != nil || len(local.Items) != 0 {
		t.Fatalf("per-Package ServiceEntries in eg-a: %d (%v)", len(local.Items), err)
	}

	// Same host and port with another protocol: the newer Package stalls
	// and the established ServiceEntry is unchanged.
	mustCreate(t, te.k8s, egressPkg("eg-c", `{"enabled":true,"hosts":["postgres.example.com"],"ports":[{"number":5432,"name":"http","protocol":"HTTP"}]}`))
	waitFor(t, func() error {
		c, err := packageCondition(t, te, "eg-c", condStalled)
		if err != nil {
			return err
		}
		if c.Status != metav1.ConditionTrue || c.Reason != "EgressConflict" {
			return fmt.Errorf("eg-c Stalled = %s/%s", c.Status, c.Reason)
		}
		return nil
	})
	var ap istiosecv1.AuthorizationPolicy
	if err := te.k8s.Get(ctx, types.NamespacedName{Namespace: waypointNS, Name: "eg-c.eg-c.db"}, &ap); !apierrors.IsNotFound(err) {
		t.Fatalf("conflicting Package's policy: %v", err)
	}

	// Removing the established routes prunes their policies, then the
	// ServiceEntry, and clears eg-c's conflict so it takes the host over.
	for _, name := range []string{"eg-a", "eg-b"} {
		if err := te.k8s.Delete(ctx, &bbv1alpha1.Package{ObjectMeta: metav1.ObjectMeta{Namespace: name, Name: name}}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() error {
		for _, name := range []string{"eg-a.eg-a.db", "eg-b.eg-b.db"} {
			if err := te.k8s.Get(ctx, types.NamespacedName{Namespace: waypointNS, Name: name}, &ap); !apierrors.IsNotFound(err) {
				return fmt.Errorf("%s still present: %v", name, err)
			}
		}
		c, err := packageCondition(t, te, "eg-c", condReady)
		if err != nil {
			return err
		}
		if c.Status != metav1.ConditionTrue {
			return fmt.Errorf("eg-c Ready = %s/%s", c.Status, c.Reason)
		}
		var se istionetv1.ServiceEntry
		if err := te.k8s.Get(ctx, sharedSE, &se); err != nil {
			return err
		}
		if len(se.Spec.Ports) != 1 || se.Spec.Ports[0].Protocol != "HTTP" {
			return fmt.Errorf("shared ServiceEntry ports = %v", se.Spec.Ports)
		}
		return nil
	})

	mustUpdate(t, te.k8s, "eg-c", "eg-c", func(p *bbv1alpha1.Package) { p.Spec.Routes = nil })
	waitFor(t, func() error {
		var se istionetv1.ServiceEntry
		if err := te.k8s.Get(ctx, sharedSE, &se); !apierrors.IsNotFound(err) {
			return fmt.Errorf("shared ServiceEntry still present: %v", err)
		}
		return nil
	})
}

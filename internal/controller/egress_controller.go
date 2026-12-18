/*
Copyright 2026 Big Bang.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package controller

import (
	"context"
	"fmt"

	istionetv1 "istio.io/client-go/pkg/apis/networking/v1"
	istiosecv1 "istio.io/client-go/pkg/apis/security/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	bbv1alpha1 "bigbang.dev/operator/api/v1alpha1"
	"bigbang.dev/operator/pkg/generator"
)

// egressKey is the single work item: every event recomputes the whole plan.
var egressKey = reconcile.Request{NamespacedName: types.NamespacedName{Name: "shared-egress"}}

// EgressReconciler renders every Package's waypoint-bound outbound routes as
// one set of cluster-wide objects (see generator.PlanSharedEgress). They
// have no owning Package, so it prunes them by label instead of relying on
// garbage collection.
type EgressReconciler struct {
	client.Client
	Scheme                *runtime.Scheme
	GlobalConfigNamespace string
	GlobalConfigName      string
}

func (r *EgressReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	shared := loadSharedConfig(ctx, r.Client, r.GlobalConfigNamespace, r.GlobalConfigName)
	// Every route would fail to resolve, and pruning would then drop all
	// egress; keep what is applied until the config is readable again.
	if shared.SharedIngressConfigError != nil {
		return ctrl.Result{}, shared.SharedIngressConfigError
	}
	shared.Scheme = r.Scheme

	var pkgs bbv1alpha1.PackageList
	if err := r.List(ctx, &pkgs); err != nil {
		return ctrl.Result{}, fmt.Errorf("list packages: %w", err)
	}
	plan, err := generator.PlanSharedEgress(pkgs.Items, shared)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, obj := range plan.Objects {
		if err := r.Patch(ctx, obj, client.Apply, client.ForceOwnership, client.FieldOwner(fieldManager)); err != nil {
			return ctrl.Result{}, fmt.Errorf("apply %s %s/%s: %w", obj.GetObjectKind().GroupVersionKind().Kind, obj.GetNamespace(), obj.GetName(), err)
		}
	}
	if err := r.prune(ctx, plan.Objects); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("reconciled shared egress", "applied", len(plan.Objects), "conflicts", len(plan.Errors))
	return ctrl.Result{}, nil
}

func (r *EgressReconciler) prune(ctx context.Context, desired []client.Object) error {
	keep := make(map[string]struct{}, len(desired))
	for _, o := range desired {
		keep[objectKey(o)] = struct{}{}
	}
	for _, list := range []client.ObjectList{&istionetv1.ServiceEntryList{}, &istiosecv1.AuthorizationPolicyList{}} {
		if err := r.List(ctx, list, client.MatchingLabels{generator.LabelEgress: generator.LabelEgressValue}); err != nil {
			return fmt.Errorf("list for prune: %w", err)
		}
		items, err := extractItems(list)
		if err != nil {
			return err
		}
		for _, item := range items {
			if _, kept := keep[objectKey(item)]; kept {
				continue
			}
			if err := r.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("delete %s %s/%s: %w", item.GetObjectKind().GroupVersionKind().Kind, item.GetNamespace(), item.GetName(), err)
			}
		}
	}
	return nil
}

func (r *EgressReconciler) SetupWithManager(mgr ctrl.Manager) error {
	enqueue := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{egressKey}
	})
	shared := predicate.NewPredicateFuncs(func(o client.Object) bool {
		return o.GetLabels()[generator.LabelEgress] == generator.LabelEgressValue
	})
	b := ctrl.NewControllerManagedBy(mgr).
		Named("egress").
		Watches(&bbv1alpha1.Package{}, enqueue, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&istionetv1.ServiceEntry{}, enqueue, builder.WithPredicates(shared)).
		Watches(&istiosecv1.AuthorizationPolicy{}, enqueue, builder.WithPredicates(shared))
	if r.GlobalConfigNamespace != "" && r.GlobalConfigName != "" {
		b = b.Watches(&corev1.ConfigMap{}, enqueue, builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetNamespace() == r.GlobalConfigNamespace && o.GetName() == r.GlobalConfigName
		})))
	}
	return b.Complete(r)
}

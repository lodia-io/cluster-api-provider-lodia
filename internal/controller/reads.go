// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// Lodia writes the status of a ControlPlane often, and a pass reads only some of it.
func readsChanged() predicate.Funcs {
	return predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		before, ok := e.ObjectOld.(*lodiav1alpha1.ControlPlane)
		after, ok2 := e.ObjectNew.(*lodiav1alpha1.ControlPlane)
		if !ok || !ok2 {
			return true
		}
		return before.Generation != after.Generation ||
			!before.DeletionTimestamp.Equal(after.DeletionTimestamp) ||
			before.Labels[clusterv1.ClusterNameLabel] != after.Labels[clusterv1.ClusterNameLabel] ||
			before.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation] != after.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation] ||
			!apiequality.Semantic.DeepEqual(before.OwnerReferences, after.OwnerReferences) ||
			!apiequality.Semantic.DeepEqual(before.Status.Endpoint, after.Status.Endpoint) ||
			kubernetesVersion(before) != kubernetesVersion(after) ||
			readConditionsChanged(before, after)
	}}
}

func kubernetesVersion(cp *lodiav1alpha1.ControlPlane) string {
	if cp.Status.Kubernetes == nil {
		return ""
	}
	return cp.Status.Kubernetes.Version
}

func readConditionsChanged(before, after *lodiav1alpha1.ControlPlane) bool {
	for _, t := range []string{lodiav1alpha1.ConditionReady, lodiav1alpha1.ConditionReachable, lodiav1alpha1.ConditionProgressing} {
		if !apiequality.Semantic.DeepEqual(meta.FindStatusCondition(before.Status.Conditions, t), meta.FindStatusCondition(after.Status.Conditions, t)) {
			return true
		}
	}
	return false
}

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

const (
	takeTheOwnerOff = iota
	takeTheFinalizerOff
	createTheNewOne
	holdTheNewOne
	makeItTheOwner
	letAToolMakeIt
)

func handover(t *testing.T, cluster *clusterv1.Cluster, deleted *v1alpha1.LodiaControlPlane) []func() error {
	t.Helper()
	saved := &v1alpha1.LodiaControlPlane{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   deleted.Namespace,
			Name:        deleted.Name,
			Labels:      deleted.Labels,
			Annotations: maps.Clone(deleted.Annotations),
			Finalizers:  []string{v1alpha1.Finalizer},
		},
		Spec: deleted.Spec,
	}
	delete(saved.Annotations, v1alpha1.UIDAnnotation)
	patch := func(obj client.Object, metadata map[string]any) error {
		raw, err := json.Marshal(map[string]any{"metadata": metadata})
		if err != nil {
			return err
		}
		return k8s.Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, raw))
	}
	return []func() error{
		takeTheOwnerOff: func() error {
			return patch(controlPlaneOf(cluster), map[string]any{"ownerReferences": nil})
		},
		takeTheFinalizerOff: func() error {
			return client.IgnoreNotFound(patch(saved.DeepCopy(), map[string]any{"finalizers": nil}))
		},
		createTheNewOne: func() error {
			return client.IgnoreAlreadyExists(k8s.Create(t.Context(), saved.DeepCopy()))
		},
		holdTheNewOne: func() error {
			return patch(saved.DeepCopy(), map[string]any{"finalizers": []string{v1alpha1.Finalizer}})
		},
		letAToolMakeIt: func() error {
			made := saved.DeepCopy()
			made.Finalizers = nil
			return k8s.Create(t.Context(), made)
		},
		makeItTheOwner: func() error {
			created := saved.DeepCopy()
			get(t, created)
			owner := metav1.NewControllerRef(created, v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))
			return patch(controlPlaneOf(cluster), map[string]any{"ownerReferences": []metav1.OwnerReference{*owner}})
		},
	}
}

func setPaused(t *testing.T, cluster *clusterv1.Cluster, paused bool) {
	t.Helper()
	before := cluster.DeepCopy()
	cluster.Spec.Paused = new(paused)
	if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
}

func lodiaControlPlaneIn(t *testing.T, ns string) *v1alpha1.LodiaControlPlane {
	t.Helper()
	list := &v1alpha1.LodiaControlPlaneList{}
	if err := k8s.List(t.Context(), list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) == 0 {
		return nil
	}
	return &list.Items[0]
}

func TestANewLodiaControlPlaneTakesOverTheControlPlaneOfOneThatWasDeletedAlone(t *testing.T) {
	all := []int{takeTheOwnerOff, takeTheFinalizerOff, createTheNewOne, holdTheNewOne, makeItTheOwner}
	for name, c := range map[string]struct {
		before, then []int
		says         string
	}{
		"in one go": {nil, all, ""},
		"after a stop with no owner of the ControlPlane":              {all[:1], all, ""},
		"after a stop with no LodiaControlPlane":                      {all[:2], all, ""},
		"after a stop with a new one that is not the owner":           {all[:3], all, "ControlPlane handed-over has no controller, and the provider leaves it alone"},
		"started over after the last step":                            {all, all, "ComponentCredential handed-over.cluster-api is controlled by LodiaControlPlane handed-over-cp (UID "},
		"started over before the Cluster is unpaused":                 {nil, slices.Concat(all, all), ""},
		"once a tool has made it again while the Cluster is paused":   {nil, []int{takeTheOwnerOff, takeTheFinalizerOff, letAToolMakeIt, createTheNewOne, holdTheNewOne, makeItTheOwner}, ""},
		"once a tool has made it again and the old one was the owner": {[]int{takeTheFinalizerOff, letAToolMakeIt}, []int{holdTheNewOne, makeItTheOwner}, "ControlPlane handed-over is controlled by LodiaControlPlane handed-over-cp (UID "},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, deleted, _, r, _ := readyControlPlane(t, "handed-over")
			running := controlPlaneOf(cluster)
			get(t, running)
			access := func() []client.Object {
				return []client.Object{credentialOf(cluster), secretOf(cluster, secret.Kubeconfig), secretOf(cluster, secret.ClusterCA)}
			}
			replaced := map[types.UID]bool{}
			for _, obj := range access() {
				get(t, obj)
				replaced[obj.GetUID()] = true
			}
			if err := k8s.Delete(t.Context(), deleted, client.PropagationPolicy(metav1.DeletePropagationForeground)); err != nil {
				t.Fatal(err)
			}
			passes(t, r, deleted)
			get(t, deleted)
			if err := unconfirmed(deleted, cluster); err != nil {
				t.Fatal(err)
			}

			steps := handover(t, cluster, deleted)
			whilePaused := func(which []int) error {
				t.Helper()
				setPaused(t, cluster, true)
				passes(t, r, deleted)
				for _, step := range which {
					if err := steps[step](); err != nil {
						t.Fatal(err)
					}
					passes(t, r, deleted)
					cp := controlPlaneOf(cluster)
					get(t, cp)
					if lcp := lodiaControlPlaneIn(t, cluster.Namespace); lcp != nil && metav1.IsControlledBy(cp, lcp) && !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
						t.Fatal("the LodiaControlPlane owns the ControlPlane without the provider's finalizer, so its next delete would not wait")
					}
				}
				setPaused(t, cluster, false)
				if lcp := lodiaControlPlaneIn(t, cluster.Namespace); lcp != nil && len(lcp.OwnerReferences) == 0 {
					updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) {
						l.OwnerReferences = []metav1.OwnerReference{{APIVersion: clusterv1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}}
					})
				}
				var err error
				for range 5 {
					err = pass(t.Context(), r, deleted)
				}
				return err
			}
			stillRuns := func() *lodiav1alpha1.ControlPlane {
				t.Helper()
				cp := controlPlaneOf(cluster)
				get(t, cp)
				if cp.UID != running.UID || cp.Generation != running.Generation || !equality.Semantic.DeepEqual(cp.Spec, running.Spec) {
					t.Fatalf("the ControlPlane is %s at generation %d with %+v, want %s at %d with %+v", cp.UID, cp.Generation, cp.Spec, running.UID, running.Generation, running.Spec)
				}
				if _, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok || !cp.DeletionTimestamp.IsZero() {
					t.Fatalf("the ControlPlane was confirmed or deleted: annotations %v, deletion %v", cp.Annotations, cp.DeletionTimestamp)
				}
				return cp
			}

			err := whilePaused(c.before)
			stillRuns()
			if (err != nil) != (c.says != "") {
				t.Fatalf("the pass after the stop returned %v", err)
			}
			if c.says != "" {
				if err := ready(lodiaControlPlaneIn(t, cluster.Namespace), metav1.ConditionFalse, v1alpha1.ObjectsControlledElsewhereReason, c.says); err != nil {
					t.Error(err)
				}
			}

			for _, obj := range access() {
				if err := k8s.Delete(t.Context(), obj); err != nil {
					t.Fatal(err)
				}
			}
			if err := whilePaused(c.then); err != nil {
				t.Fatal(err)
			}
			lcp := lodiaControlPlaneIn(t, cluster.Namespace)
			if lcp == nil || lcp.UID == deleted.UID || !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
				t.Fatalf("the LodiaControlPlane is %+v, want a new one with the provider's finalizer", lcp)
			}
			if cp := stillRuns(); !metav1.IsControlledBy(cp, lcp) {
				t.Errorf("the owners of the ControlPlane are %v, want the LodiaControlPlane %s", cp.OwnerReferences, lcp.UID)
			}
			for _, obj := range access() {
				get(t, obj)
				if replaced[obj.GetUID()] || !metav1.IsControlledBy(obj, lcp) {
					t.Errorf("%T %s has the UID %s and the owners %v, want a new one of the LodiaControlPlane %s", obj, obj.GetName(), obj.GetUID(), obj.GetOwnerReferences(), lcp.UID)
				}
			}
			if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
				t.Error(err)
			}
			initialized(t, lcp)
			if managed := lcp.Status.ExternalManagedControlPlane; managed == nil || !*managed {
				t.Error("externalManagedControlPlane is not true, and Cluster API drains no machine without it")
			}
		})
	}
}

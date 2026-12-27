// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

func TestDeletingTheClusterConfirmsAndDeletesTheControlPlaneAndWaitsUntilItIsGone(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "gamma")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	before := cp.DeepCopy()
	cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}

	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		get(t, cp)
		if cp.DeletionTimestamp.IsZero() {
			return errors.New("the ControlPlane is not being deleted")
		}
		get(t, lcp)
		if err := ready(lcp, metav1.ConditionFalse, clusterv1.DeletingReason, pointsToDeleting); err != nil {
			return err
		}
		return deletingIs(lcp, v1alpha1.WaitingForControlPlaneDeletionReason, "waiting for ControlPlane "+ns+"/gamma to be deleted")
	})
	if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	available(t, lcp, metav1.ConditionFalse, clusterv1.DeletingReason)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}

	before = cp.DeepCopy()
	cp.Finalizers = nil
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(lcp), lcp); err == nil {
			return fmt.Errorf("the LodiaControlPlane is still there with finalizers %v", lcp.Finalizers)
		} else if !apierrors.IsNotFound(err) {
			return err
		}
		return nil
	})
	absent(t, cp)
}

func TestAPersonsKeepSnapshotsSurvivesTheConfirmation(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "keepdel")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	if _, ok := cp.Annotations[lodiav1alpha1.KeepSnapshotsAnnotation]; ok {
		t.Fatalf("the provider wrote %s: %v", lodiav1alpha1.KeepSnapshotsAnnotation, cp.Annotations)
	}
	before := cp.DeepCopy()
	cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
	metav1.SetMetaDataAnnotation(&cp.ObjectMeta, lodiav1alpha1.KeepSnapshotsAnnotation, "true")
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before), client.FieldOwner("person")); err != nil {
		t.Fatal(err)
	}

	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		get(t, cp)
		if cp.DeletionTimestamp.IsZero() {
			return errors.New("the ControlPlane is not being deleted")
		}
		return nil
	})
	if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	if got := cp.Annotations[lodiav1alpha1.KeepSnapshotsAnnotation]; got != "true" {
		t.Errorf("%s is %q after the confirmation, want the person's true", lodiav1alpha1.KeepSnapshotsAnnotation, got)
	}
	before = cp.DeepCopy()
	cp.Finalizers = nil
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
}

func startDeletingTheCluster(t *testing.T, cluster *clusterv1.Cluster) {
	t.Helper()
	before := cluster.DeepCopy()
	controllerutil.AddFinalizer(cluster, clusterv1.ClusterFinalizer)
	if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Delete(t.Context(), cluster); err != nil {
		t.Fatal(err)
	}
}

func unconfirmed(lcp *v1alpha1.LodiaControlPlane, cluster *clusterv1.Cluster) error {
	if err := ready(lcp, metav1.ConditionFalse, clusterv1.DeletingReason, pointsToDeleting); err != nil {
		return err
	}
	message := fmt.Sprintf(
		"ControlPlane %s still runs, since Cluster %s is not being deleted: pause the Cluster now, as Cluster API drains no machine that it removes meanwhile; to keep the cluster, hand the ControlPlane over to a new LodiaControlPlane; to end it, unpause and delete the Cluster",
		cluster.Name, cluster.Name)
	if c := condition(lcp, clusterv1.DeletingCondition); c == nil || c.Status != metav1.ConditionTrue || c.Reason != v1alpha1.DeletionNotConfirmedReason || c.Message != message {
		return fmt.Errorf("Deleting is %+v, want True %s %q", c, v1alpha1.DeletionNotConfirmedReason, message)
	}
	return nil
}

var confirmations = map[string]func(*testing.T, *clusterv1.Cluster){
	"the Cluster deleted": startDeletingTheCluster,
	"the ControlPlane confirmed by hand": func(t *testing.T, cluster *clusterv1.Cluster) {
		annotateConfirmed(t, cluster, "true")
	},
}

func annotateConfirmed(t *testing.T, cluster *clusterv1.Cluster, value string) {
	t.Helper()
	cp := controlPlaneOf(cluster)
	get(t, cp)
	before := cp.DeepCopy()
	metav1.SetMetaDataAnnotation(&cp.ObjectMeta, lodiav1alpha1.DeletionConfirmedAnnotation, value)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
}

func TestNoDeleteIsSentUntilTheControlPlaneIsConfirmed(t *testing.T) {
	for name, confirm := range confirmations {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, _, _ := readyControlPlane(t, "unsent")
			sent := 0
			r := direct(t, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					sent++
					get(t, cp)
					if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
						t.Errorf("a delete was sent while %s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
						return errors.New("not confirmed")
					}
					return c.Delete(ctx, obj, opts...)
				},
			})
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			waits := func() {
				t.Helper()
				passes(t, r, lcp)
				get(t, lcp)
				if err := unconfirmed(lcp, cluster); err != nil {
					t.Error(err)
				}
			}
			waits()
			reported := lcp.ResourceVersion
			waits()
			if lcp.ResourceVersion != reported {
				t.Error("a pass that waits changed the LodiaControlPlane")
			}
			for _, value := range []string{"false", "True"} {
				annotateConfirmed(t, cluster, value)
				waits()
			}
			if sent != 0 {
				t.Fatalf("%d deletes were sent", sent)
			}

			confirm(t, cluster)
			passes(t, r, lcp)
			if sent != 1 {
				t.Errorf("%d deletes were sent after the confirmation, want one", sent)
			}
			absent(t, cp)
			passes(t, r, lcp)
			absent(t, lcp)
		})
	}
}

func TestALodiaControlPlaneDeletedAloneLeavesTheControlPlaneUnconfirmedAndSaysSo(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "alone")
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		passes(t, r, lcp)
		get(t, lcp)
		if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
			t.Fatalf("finalizers %v", lcp.Finalizers)
		}
		get(t, cp)
		if !cp.DeletionTimestamp.IsZero() {
			t.Fatal("the ControlPlane is being deleted")
		}
		if got, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok {
			t.Fatalf("the provider confirmed the ControlPlane: %q", got)
		}
	}
	if err := unconfirmed(lcp, cluster); err != nil {
		t.Error(err)
	}
	available(t, lcp, metav1.ConditionFalse, clusterv1.DeletingReason)
}

func TestOnlyAnUnconfirmedDeletionInTheForegroundGivesUpItsFinalizer(t *testing.T) {
	for name, c := range map[string]struct {
		meanwhile func(*testing.T, *clusterv1.Cluster, *v1alpha1.LodiaControlPlane)
		reason    string
		left      []string
	}{
		"with the Cluster alive": {
			func(*testing.T, *clusterv1.Cluster, *v1alpha1.LodiaControlPlane) {},
			v1alpha1.DeletionNotConfirmedReason, []string{v1alpha1.Finalizer},
		},
		"without an owner reference": {
			func(t *testing.T, _ *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) {
				updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.OwnerReferences = nil })
			},
			v1alpha1.WaitingForOwnerReferenceReason, []string{v1alpha1.Finalizer},
		},
		"with the Cluster being deleted": {
			func(t *testing.T, cluster *clusterv1.Cluster, _ *v1alpha1.LodiaControlPlane) {
				startDeletingTheCluster(t, cluster)
			},
			v1alpha1.WaitingForControlPlaneDeletionReason, []string{v1alpha1.Finalizer, metav1.FinalizerDeleteDependents},
		},
		"with the ControlPlane confirmed by hand": {
			func(t *testing.T, cluster *clusterv1.Cluster, _ *v1alpha1.LodiaControlPlane) {
				annotateConfirmed(t, cluster, "true")
			},
			v1alpha1.WaitingForControlPlaneDeletionReason, []string{v1alpha1.Finalizer, metav1.FinalizerDeleteDependents},
		},
		"without the provider's finalizer": {
			func(t *testing.T, _ *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) {
				updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { controllerutil.RemoveFinalizer(l, v1alpha1.Finalizer) })
			},
			v1alpha1.DeletionNotConfirmedReason, []string{metav1.FinalizerDeleteDependents},
		},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, r, _ := readyControlPlane(t, "foreground")
			before := cp.DeepCopy()
			cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
			if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}
			if err := k8s.Delete(t.Context(), lcp, client.PropagationPolicy(metav1.DeletePropagationForeground)); err != nil {
				t.Fatal(err)
			}
			get(t, lcp)
			if want := []string{v1alpha1.Finalizer, metav1.FinalizerDeleteDependents}; !slices.Equal(lcp.Finalizers, want) {
				t.Fatalf("finalizers %v before the pass, want %v", lcp.Finalizers, want)
			}
			c.meanwhile(t, cluster, lcp)

			for range 2 {
				passes(t, r, lcp)
				get(t, lcp)
				if !slices.Equal(lcp.Finalizers, c.left) {
					t.Errorf("finalizers %v, want %v", lcp.Finalizers, c.left)
				}
				if got := condition(lcp, clusterv1.DeletingCondition); got == nil || got.Reason != c.reason {
					t.Errorf("Deleting is %+v, want the reason %s", got, c.reason)
				}
			}
		})
	}
}

func TestAnUnconfirmedDeletionGoesOnOnceTheClusterIsDeletedOrTheControlPlaneConfirmed(t *testing.T) {
	for name, confirm := range confirmations {
		t.Run(name, func(t *testing.T) {
			ns := namespace(t)
			startManager(t, ns)
			cluster, lcp := create(t, ns, "unconfirmed")
			cp := controlPlaneOf(cluster)
			eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
			before := cp.DeepCopy()
			cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
			if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			eventually(t, func() error {
				get(t, lcp)
				return unconfirmed(lcp, cluster)
			})
			settled(t, lcp)

			confirm(t, cluster)
			eventually(t, func() error {
				get(t, cp)
				if cp.DeletionTimestamp.IsZero() {
					return errors.New("the ControlPlane is not being deleted")
				}
				get(t, lcp)
				if err := ready(lcp, metav1.ConditionFalse, clusterv1.DeletingReason, pointsToDeleting); err != nil {
					return err
				}
				return deletingIs(lcp, v1alpha1.WaitingForControlPlaneDeletionReason, "waiting for ControlPlane "+ns+"/unconfirmed to be deleted")
			})
		})
	}
}

func deleteTheCluster(t *testing.T, cluster *clusterv1.Cluster) {
	t.Helper()
	if err := k8s.Delete(t.Context(), cluster); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(cluster), cluster); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the Cluster: %w", err)
		}
		return nil
	})
}

func TestTheControlPlaneIsConfirmedBeforeTheFinalizerGoesOnceTheClusterIsGone(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "phi")
	deleteTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	absent(t, lcp)
	get(t, cp)
	if !cp.DeletionTimestamp.IsZero() {
		t.Error("the provider deleted the ControlPlane the garbage collector owns")
	}
	if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	if err := k8s.Delete(t.Context(), cp, client.Preconditions{UID: &cp.UID}); err != nil {
		t.Errorf("the garbage collector's delete: %v", err)
	}
}

func TestAFailedConfirmationKeepsTheFinalizerOnceTheClusterIsGone(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "phi-confirm")
	deleteTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("etcdserver: leader changed")
	failing := direct(t, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if isControlPlane(obj) {
				return failure
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	if err := pass(t.Context(), failing, lcp); !errors.Is(err, failure) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
	get(t, cp)
	if got, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	passes(t, r, lcp)
	absent(t, lcp)
}

func answeringClusterReads(t *testing.T, answer func(error) error) *controller.Reconciler {
	t.Helper()
	return direct(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			if _, ok := obj.(*clusterv1.Cluster); ok {
				return answer(err)
			}
			return err
		},
	})
}

func staysUnconfirmed(t *testing.T, lcp *v1alpha1.LodiaControlPlane, cp *lodiav1alpha1.ControlPlane) {
	t.Helper()
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
	get(t, cp)
	if _, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok || !cp.DeletionTimestamp.IsZero() {
		t.Errorf("the ControlPlane was confirmed or deleted: annotations %v, deletion %v", cp.Annotations, cp.DeletionTimestamp)
	}
}

func TestAClusterThatOnlyTheCacheDoesNotShowIsNotGone(t *testing.T) {
	for name, replace := range map[string]func(*testing.T, *clusterv1.Cluster){
		"the one that owns the LodiaControlPlane": func(*testing.T, *clusterv1.Cluster) {},
		"one made since under its name": func(t *testing.T, cluster *clusterv1.Cluster) {
			again := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: cluster.Name}, Spec: cluster.Spec}
			deleteTheCluster(t, cluster)
			if err := k8s.Create(t.Context(), again); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, r, _ := readyControlPlane(t, "lagging")
			replace(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			lagging := answeringClusterReads(t, func(error) error {
				return apierrors.NewNotFound(schema.GroupResource{Group: clusterv1.GroupVersion.Group, Resource: "clusters"}, "lagging")
			})
			lagging.APIReader = r.APIReader

			fails(t, lagging, lcp, "the API server has Cluster lagging, which the cache does not show")
			staysUnconfirmed(t, lcp, cp)
			deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.InternalErrorReason,
				"ControlPlane lagging is not deleted yet: the provider tries again, and its log has the reason")

			passes(t, r, lcp)
			staysUnconfirmed(t, lcp, cp)
			if err := unconfirmed(lcp, cluster); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestAGoneClusterIsReadPastTheCacheOnceAndAFailedReadConfirmsNothing(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "read-past")
	reads := 0
	var failure error
	r.APIReader = answeringClusterReads(t, func(err error) error {
		reads++
		return cmp.Or(failure, err)
	}).APIReader
	passes(t, r, lcp)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	if reads != 0 {
		t.Errorf("%d reads of a Cluster past the cache, which shows it", reads)
	}

	deleteTheCluster(t, cluster)
	failure = apierrors.NewServiceUnavailable("the API server is restarting")
	if err := pass(t.Context(), r, lcp); !apierrors.IsServiceUnavailable(err) {
		t.Fatalf("the pass returned %v", err)
	}
	staysUnconfirmed(t, lcp, cp)
	deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.InternalErrorReason,
		"ControlPlane read-past is not deleted yet: the provider tries again, and its log has the reason")

	reads, failure = 0, nil
	passes(t, r, lcp)
	absent(t, lcp)
	get(t, cp)
	if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	if reads != 1 {
		t.Errorf("%d reads of the gone Cluster past the cache, want one", reads)
	}
}

func TestADeletedLodiaControlPlaneWithoutTheOwnerReferenceWaitsForIt(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "phi-ref")
	startDeletingTheCluster(t, cluster)
	owners := lcp.OwnerReferences
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.OwnerReferences = nil })
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		passes(t, r, lcp)
		get(t, lcp)
		if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
			t.Fatalf("finalizers %v", lcp.Finalizers)
		}
		get(t, cp)
		if _, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok || !cp.DeletionTimestamp.IsZero() {
			t.Fatalf("the ControlPlane was confirmed or deleted: annotations %v, deletion %v", cp.Annotations, cp.DeletionTimestamp)
		}
		deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForOwnerReferenceReason,
			"the LodiaControlPlane names no Cluster as its owner, so the provider deletes nothing; Cluster API writes the owner reference again while the Cluster exists and is not paused")
		theOtherConditionsPointToDeleting(t, lcp)
	}

	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.OwnerReferences = owners })
	passes(t, r, lcp)
	absent(t, cp)
}

func TestAFailedFinalizerRemovalIsRetried(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "phi-failed")
	deleteTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("etcdserver: leader changed")
	failing := direct(t, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*v1alpha1.LodiaControlPlane); ok {
				return failure
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	if err := pass(t.Context(), failing, lcp); !errors.Is(err, failure) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
	get(t, cp)
	if got := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; got != "true" {
		t.Errorf("%s is %q", lodiav1alpha1.DeletionConfirmedAnnotation, got)
	}
	passes(t, r, lcp)
	absent(t, lcp)
}

func TestATransientClusterReadWhileDeletingKeepsTheFinalizer(t *testing.T) {
	_, lcp, _, _, _ := readyControlPlane(t, "phi-read")
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	unavailable := direct(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*clusterv1.Cluster); ok {
				return apierrors.NewServiceUnavailable("the API server is restarting")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	if err := pass(t.Context(), unavailable, lcp); !apierrors.IsServiceUnavailable(err) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
}

func TestAGoneClusterKeepsTheFinalizerUntilDeletion(t *testing.T) {
	cluster, lcp, _, r, _ := readyControlPlane(t, "phi-kept")
	deleteTheCluster(t, cluster)

	if err := pass(t.Context(), r, lcp); !apierrors.IsNotFound(err) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
}

func TestAReadErrorWhileDeletingKeepsTheFinalizer(t *testing.T) {
	for name, remove := range map[string]func(*testing.T, *clusterv1.Cluster){
		"the Cluster being deleted": startDeletingTheCluster,
		"the Cluster gone":          deleteTheCluster,
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, r, _ := readyControlPlane(t, "read-error")
			remove(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			unavailable := direct(t, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if isControlPlane(obj) {
						return apierrors.NewServiceUnavailable("the API server is restarting")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
			if err := pass(t.Context(), unavailable, lcp); !apierrors.IsServiceUnavailable(err) {
				t.Fatalf("the pass returned %v", err)
			}
			get(t, lcp)
			if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
				t.Errorf("finalizers %v", lcp.Finalizers)
			}
			deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.InternalErrorReason,
				"ControlPlane read-error is not deleted yet: the provider tries again, and its log has the reason")
			get(t, cp)
			if _, ok := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok || !cp.DeletionTimestamp.IsZero() {
				t.Errorf("the ControlPlane was confirmed or deleted: annotations %v, deletion %v", cp.Annotations, cp.DeletionTimestamp)
			}

			for range 2 {
				passes(t, r, lcp)
			}
			absent(t, lcp)
		})
	}
}

func TestAFailedDeleteIsReturnedAndKeepsTheFinalizer(t *testing.T) {
	cluster, lcp, cp, _, _ := readyControlPlane(t, "delete-error")
	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("the API server refused the delete")
	failing := direct(t, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return failure
		},
	})

	if err := pass(t.Context(), failing, lcp); !errors.Is(err, failure) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Errorf("finalizers %v", lcp.Finalizers)
	}
	deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.InternalErrorReason,
		"ControlPlane delete-error is not deleted yet: the provider tries again, and its log has the reason")
	if err := ready(lcp, metav1.ConditionFalse, clusterv1.DeletingReason, pointsToDeleting); err != nil {
		t.Error(err)
	}
	get(t, cp)
	if !cp.DeletionTimestamp.IsZero() {
		t.Error("the ControlPlane is being deleted")
	}
}

func TestNoOwnerReferenceAndNoDeletionWaits(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "no-owner")
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.OwnerReferences = nil })

	passes(t, direct(t, interceptor.Funcs{}), lcp)
	get(t, lcp)
	if len(lcp.Finalizers) != 0 {
		t.Errorf("finalizers %v, want none before an owner reference", lcp.Finalizers)
	}
	absent(t, controlPlaneOf(cluster))
}

func TestAForbiddenDeleteOfAConfirmedControlPlaneIsReturnedForARetry(t *testing.T) {
	for name, confirm := range confirmations {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, _, _, _ := readyControlPlane(t, "forbidden-deleting")
			confirm(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			answer := apierrors.NewForbidden(schema.GroupResource{Group: "lodia.io", Resource: "controlplanes"}, cluster.Name, nil)
			forbidden := direct(t, interceptor.Funcs{
				Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return answer },
			})
			if err := pass(t.Context(), forbidden, lcp); !apierrors.IsForbidden(err) {
				t.Fatalf("the pass returned %v, want the refusal returned for a retry", err)
			}
			get(t, lcp)
			deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.RefusedReason, "the API server refuses the deletion of ControlPlane forbidden-deleting: "+answer.Error())
			if err := ready(lcp, metav1.ConditionFalse, clusterv1.DeletingReason, pointsToDeleting); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestAGoneClusterLeavesAControlPlaneOfAnotherOwnerUnconfirmedAndReleasesTheFinalizer(t *testing.T) {
	ns := namespace(t)
	_, foreign := leftoverOfAnotherOwner(t, ns, "foreign-gone")
	cluster, lcp := create(t, ns, "foreign-gone")
	r := direct(t, interceptor.Funcs{})
	untilBlockMove(t, r, lcp)
	get(t, lcp)
	if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
		t.Fatalf("finalizers %v", lcp.Finalizers)
	}
	deleteTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	absent(t, lcp)
	get(t, foreign)
	if _, ok := foreign.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; ok {
		t.Error("the ControlPlane of another owner was confirmed")
	}
}

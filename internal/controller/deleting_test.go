// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

const pointsToDeleting = "the LodiaControlPlane is being deleted: its condition Deleting says what it waits for"

func deletingIs(lcp *v1alpha1.LodiaControlPlane, reason, message string) error {
	c := condition(lcp, clusterv1.DeletingCondition)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != reason || !strings.Contains(c.Message, message) {
		return fmt.Errorf("Deleting is %+v, want True %s with %q", c, reason, message)
	}
	return nil
}

func deletingSays(t *testing.T, lcp *v1alpha1.LodiaControlPlane, status metav1.ConditionStatus, reason, message string) {
	t.Helper()
	if c := condition(lcp, clusterv1.DeletingCondition); c == nil || c.Status != status || c.Reason != reason || c.Message != message {
		t.Errorf("Deleting is %+v, want %s %s %q", c, status, reason, message)
	}
}

func theOtherConditionsPointToDeleting(t *testing.T, lcp *v1alpha1.LodiaControlPlane) {
	t.Helper()
	for _, conditionType := range []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.RollingOutCondition} {
		if c := condition(lcp, conditionType); c == nil || c.Status != metav1.ConditionFalse || c.Reason != clusterv1.DeletingReason || c.Message != pointsToDeleting {
			t.Errorf("%s is %+v, want False %s %q", conditionType, c, clusterv1.DeletingReason, pointsToDeleting)
		}
	}
}

func countingStatusPatches(t *testing.T, sent *int) *controller.Reconciler {
	t.Helper()
	return direct(t, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			*sent++
			return c.SubResource(subResource).Patch(ctx, obj, patch, opts...)
		},
	})
}

func deletedAndHeld(t *testing.T, name string) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane, *controller.Reconciler) {
	t.Helper()
	cluster, lcp, cp, r, _ := readyControlPlane(t, name)
	before := cp.DeepCopy()
	cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, cp)
	if cp.DeletionTimestamp.IsZero() {
		t.Fatal("the ControlPlane is not being deleted")
	}
	return cluster, lcp, cp, r
}

func lodiaSaysReady(t *testing.T, cp *lodiav1alpha1.ControlPlane, observed int64, reason, message string) {
	t.Helper()
	get(t, cp)
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
		Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: reason, Message: message, ObservedGeneration: observed,
	})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
}

func TestLodiasDeletionMessageIsCopiedWithItsAttributionAndFollowsIt(t *testing.T) {
	_, lcp, cp, r := deletedAndHeld(t, "copied")
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason, "waiting for ControlPlane "+cp.Namespace+"/copied to be deleted")

	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonDeleting, "DatastoreReady: deleting the snapshots under s3://bucket/prefix")
	passes(t, r, lcp)
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason,
		"ControlPlane "+cp.Namespace+"/copied: DatastoreReady: deleting the snapshots under s3://bucket/prefix")
	theOtherConditionsPointToDeleting(t, lcp)

	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonDeleting, "DatastoreReady: the store refused the delete: AccessDenied")
	passes(t, r, lcp)
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason,
		"ControlPlane "+cp.Namespace+"/copied: DatastoreReady: the store refused the delete: AccessDenied")
	theOtherConditionsPointToDeleting(t, lcp)
}

func TestALongMessageOfLodiasArrivesWhole(t *testing.T) {
	_, lcp, cp, r := deletedAndHeld(t, "long")
	message := "DatastoreReady: " + strings.Repeat("the store refused the delete of a key. ", 200)
	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonDeleting, message)

	passes(t, r, lcp)
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason, "ControlPlane "+cp.Namespace+"/long: "+message)
}

func TestAReadyFromBeforeTheDeletionIsNotCopiedAndADeletingOneAtAnOlderGenerationIs(t *testing.T) {
	_, lcp, cp, r := deletedAndHeld(t, "before")
	waiting := "waiting for ControlPlane " + cp.Namespace + "/before to be deleted"

	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonRefused, "AccessReady: a refusal from before the deletion")
	passes(t, r, lcp)
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason, waiting)

	older := cp.Generation
	before := cp.DeepCopy()
	cp.Spec.Paused = new(true)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	get(t, cp)
	if cp.Generation == older {
		t.Fatalf("the edit left the generation at %d", older)
	}
	lodiaSaysReady(t, cp, older, lodiav1alpha1.ReasonDeleting, "DatastoreReady: deleting the snapshots")
	passes(t, r, lcp)
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.WaitingForControlPlaneDeletionReason, "ControlPlane "+cp.Namespace+"/before: DatastoreReady: deleting the snapshots")
}

func TestAFailedDeleteReplacesDeletionNotConfirmedAndIsReturned(t *testing.T) {
	cluster, lcp, _, r, _ := readyControlPlane(t, "replaced")
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	if err := unconfirmed(lcp, cluster); err != nil {
		t.Fatal(err)
	}

	annotateConfirmed(t, cluster, "true")
	failure := errors.New("the API server refused the delete")
	failing := direct(t, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return failure },
	})
	if err := pass(t.Context(), failing, lcp); !errors.Is(err, failure) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.InternalErrorReason, "ControlPlane replaced is not deleted yet: the provider tries again, and its log has the reason")
}

func TestAnotherFinalizerKeepsTheLodiaControlPlaneWhichSaysTheDeletionCompleted(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "kept")
	const other = "example.com/other"
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { controllerutil.AddFinalizer(l, other) })
	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	absent(t, cp)
	passes(t, r, lcp)
	get(t, lcp)
	if len(lcp.Finalizers) != 1 || lcp.Finalizers[0] != other {
		t.Errorf("finalizers %v, want %s alone", lcp.Finalizers, other)
	}
	deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.DeletionCompletedReason, "Deletion completed")
	theOtherConditionsPointToDeleting(t, lcp)
}

func TestAnObjectThatIsNotBeingDeletedSaysSo(t *testing.T) {
	_, lcp, _, _, _ := readyControlPlane(t, "living")
	deletingSays(t, lcp, metav1.ConditionFalse, clusterv1.NotDeletingReason, "")
}

func TestTheManagersPatchOwnsItsConditionsAndOverwritesForeignValues(t *testing.T) {
	cluster, lcp, _, _, _ := readyControlPlane(t, "owned")
	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	foreign := direct(t, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			other := &v1alpha1.LodiaControlPlane{}
			if err := k8s.Get(ctx, client.ObjectKeyFromObject(lcp), other); err != nil {
				return err
			}
			for _, conditionType := range []string{clusterv1.ReadyCondition, clusterv1.AvailableCondition, clusterv1.RollingOutCondition, clusterv1.DeletingCondition} {
				conditions.Set(other, metav1.Condition{Type: conditionType, Status: metav1.ConditionTrue, Reason: "Foreign", Message: "another writer"})
			}
			if err := k8s.Status().Update(ctx, other); err != nil {
				return err
			}
			return c.Delete(ctx, obj, opts...)
		},
	})

	if err := pass(t.Context(), foreign, lcp); err != nil {
		t.Fatalf("the pass returned %v, want the foreign values overwritten", err)
	}
	get(t, lcp)
	if err := deletingIs(lcp, v1alpha1.WaitingForControlPlaneDeletionReason, "waiting for ControlPlane"); err != nil {
		t.Error(err)
	}
	theOtherConditionsPointToDeleting(t, lcp)
}

func TestTheLastPassOfADeletionWritesNoConditions(t *testing.T) {
	t.Run("the ControlPlane gone", func(t *testing.T) {
		_, lcp, cp, _ := deletedAndHeld(t, "last")
		before := cp.DeepCopy()
		cp.Finalizers = nil
		if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		absent(t, cp)
		sent := 0
		passes(t, countingStatusPatches(t, &sent), lcp)
		absent(t, lcp)
		if sent != 0 {
			t.Errorf("the pass sent %d status patches", sent)
		}
	})
	for name, remove := range map[string]func(*testing.T, *clusterv1.Cluster){
		"the ControlPlane never created":                      startDeletingTheCluster,
		"the ControlPlane never created and the Cluster gone": deleteTheCluster,
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp := create(t, namespace(t), "last-none")
			sent := 0
			r := countingStatusPatches(t, &sent)
			untilBlockMove(t, r, lcp)
			remove(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			sent = 0
			passes(t, r, lcp)
			absent(t, lcp)
			if sent != 0 {
				t.Errorf("the pass sent %d status patches", sent)
			}
		})
	}
	t.Run("the Cluster gone", func(t *testing.T) {
		cluster, lcp, _, _, _ := readyControlPlane(t, "last-gone")
		deleteTheCluster(t, cluster)
		if err := k8s.Delete(t.Context(), lcp); err != nil {
			t.Fatal(err)
		}
		sent := 0
		passes(t, countingStatusPatches(t, &sent), lcp)
		absent(t, lcp)
		if sent != 0 {
			t.Errorf("the pass sent %d status patches", sent)
		}
	})
}

func TestThePassThatWritesTheAnnotationsWritesNoStatus(t *testing.T) {
	_, lcp := create(t, namespace(t), "annotated")
	sent := 0
	r := countingStatusPatches(t, &sent)
	for range 5 {
		sent = 0
		passes(t, r, lcp)
		get(t, lcp)
		if _, ok := lcp.Annotations[v1alpha1.UIDAnnotation]; ok {
			if sent != 0 {
				t.Errorf("the pass sent %d status patches", sent)
			}
			return
		}
	}
	t.Fatal("no UID annotation after five passes")
}

func TestARefusedConfirmationIsNamedInDeletingAndReturned(t *testing.T) {
	answer := apierrors.NewBadRequest(`admission webhook "policies.example.com" denied the request: annotations are frozen`)
	refusing := interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if isControlPlane(obj) {
				return answer
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	}
	for name, remove := range map[string]func(*testing.T, *clusterv1.Cluster){
		"the Cluster being deleted": startDeletingTheCluster,
		"the Cluster gone":          deleteTheCluster,
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, _, _, _ := readyControlPlane(t, "confirmed")
			remove(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			if err := pass(t.Context(), direct(t, refusing), lcp); !errors.Is(err, answer) {
				t.Fatalf("the pass returned %v", err)
			}
			get(t, lcp)
			if !controllerutil.ContainsFinalizer(lcp, v1alpha1.Finalizer) {
				t.Errorf("finalizers %v", lcp.Finalizers)
			}
			deletingSays(t, lcp, metav1.ConditionTrue, v1alpha1.RefusedReason, "the API server refuses the deletion of ControlPlane confirmed: "+answer.Error())
			theOtherConditionsPointToDeleting(t, lcp)
		})
	}
}

func TestAMissingOwnerReferenceLeavesTheClustersPauseAndHeedsTheAnnotation(t *testing.T) {
	cluster, lcp, _, r, _ := readyControlPlane(t, "unowned")
	before := cluster.DeepCopy()
	cluster.Spec.Paused = new(true)
	if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) {
		l.OwnerReferences = nil
		metav1.SetMetaDataAnnotation(&l.ObjectMeta, clusterv1.PausedAnnotation, "true")
	})
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		passes(t, r, lcp)
	}
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionFalse, clusterv1.NotDeletingReason, "")

	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { delete(l.Annotations, clusterv1.PausedAnnotation) })
	passes(t, r, lcp)
	get(t, lcp)
	if err := deletingIs(lcp, v1alpha1.WaitingForOwnerReferenceReason, "the LodiaControlPlane names no Cluster as its owner"); err != nil {
		t.Error(err)
	}
	if c := condition(lcp, clusterv1.PausedCondition); c == nil || c.Status != metav1.ConditionTrue {
		t.Errorf("Paused is %+v while the Cluster is paused", c)
	}
}

func TestThePatchOnceTheClusterIsGoneOwnsDeletingAndOverwritesAForeignValue(t *testing.T) {
	cluster, lcp, _, _, _ := readyControlPlane(t, "owned-gone")
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { controllerutil.AddFinalizer(l, "example.com/other") })
	deleteTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	foreign := direct(t, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if isControlPlane(obj) {
				other := &v1alpha1.LodiaControlPlane{}
				if err := k8s.Get(ctx, client.ObjectKeyFromObject(lcp), other); err != nil {
					return err
				}
				conditions.Set(other, metav1.Condition{Type: clusterv1.DeletingCondition, Status: metav1.ConditionTrue, Reason: "Foreign", Message: "another writer"})
				if err := k8s.Status().Update(ctx, other); err != nil {
					return err
				}
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	if err := pass(t.Context(), foreign, lcp); err != nil {
		t.Fatalf("the pass returned %v, want the foreign value overwritten", err)
	}
	get(t, lcp)
	deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.DeletionCompletedReason, "Deletion completed")
}

func TestAnotherFinalizerShowsTheDeletionCompletedWhereTheProviderLeavesTheControlPlane(t *testing.T) {
	const other = "example.com/other"
	for name, prepared := range map[string]func(*testing.T) (*v1alpha1.LodiaControlPlane, *controller.Reconciler){
		"the Cluster gone": func(t *testing.T) (*v1alpha1.LodiaControlPlane, *controller.Reconciler) {
			cluster, lcp, _, r, _ := readyControlPlane(t, "left")
			deleteTheCluster(t, cluster)
			return lcp, r
		},
		"the ControlPlane another controller's": func(t *testing.T) (*v1alpha1.LodiaControlPlane, *controller.Reconciler) {
			ns := namespace(t)
			leftoverOfAnotherOwner(t, ns, "left")
			cluster, lcp := create(t, ns, "left")
			r := direct(t, interceptor.Funcs{})
			untilBlockMove(t, r, lcp)
			startDeletingTheCluster(t, cluster)
			return lcp, r
		},
		"neither the owner reference nor the provider's finalizer": func(t *testing.T) (*v1alpha1.LodiaControlPlane, *controller.Reconciler) {
			_, lcp, _, r, _ := readyControlPlane(t, "left")
			updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.OwnerReferences, l.Finalizers = nil, nil })
			return lcp, r
		},
	} {
		t.Run(name, func(t *testing.T) {
			lcp, r := prepared(t)
			updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { controllerutil.AddFinalizer(l, other) })
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
			passes(t, r, lcp)
			get(t, lcp)
			if len(lcp.Finalizers) != 1 || lcp.Finalizers[0] != other {
				t.Errorf("finalizers %v, want %s alone", lcp.Finalizers, other)
			}
			deletingSays(t, lcp, metav1.ConditionTrue, clusterv1.DeletionCompletedReason, "Deletion completed")
			theOtherConditionsPointToDeleting(t, lcp)
		})
	}
}

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/google/go-cmp/cmp"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

func logsOverThreePasses(t *testing.T, r *controller.Reconciler, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, want ...string) {
	t.Helper()
	var got []string
	log := funcr.NewJSON(func(line string) {
		var act struct {
			Msg, Reason  string
			ControlPlane struct{ Namespace, Name string }
		}
		if err := json.Unmarshal([]byte(line), &act); err != nil {
			t.Errorf("%s: %v", line, err)
		}
		if act.ControlPlane.Namespace == cluster.Namespace && act.ControlPlane.Name == cluster.Name {
			got = append(got, act.Msg+"|"+act.Reason)
		}
	}, funcr.Options{})
	for range 3 {
		if err := pass(ctrl.LoggerInto(t.Context(), log), r, lcp); err != nil {
			t.Fatal(err)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the log of the acts on the ControlPlane (-want +got):\n%s", diff)
	}
}

func TestEachActOnTheControlPlaneIsLoggedOnce(t *testing.T) {
	deleted := func(t *testing.T, lcp *v1alpha1.LodiaControlPlane) {
		t.Helper()
		updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { controllerutil.AddFinalizer(l, "example.com/other") })
		if err := k8s.Delete(t.Context(), lcp); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("from its creation to its end", func(t *testing.T) {
		cluster, lcp := create(t, namespace(t), "acts")
		r := direct(t, interceptor.Funcs{})
		untilBlockMove(t, r, lcp)
		logsOverThreePasses(t, r, cluster, lcp, "created the ControlPlane|")
		updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
		logsOverThreePasses(t, r, cluster, lcp)

		cp := controlPlaneOf(cluster)
		get(t, cp)
		before := cp.DeepCopy()
		cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
		if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		startDeletingTheCluster(t, cluster)
		deleted(t, lcp)
		logsOverThreePasses(t, r, cluster, lcp, "confirmed the deletion of the ControlPlane|", "asked Lodia to delete the ControlPlane|")

		get(t, cp)
		before = cp.DeepCopy()
		cp.Finalizers = nil
		if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		logsOverThreePasses(t, r, cluster, lcp, "releasing the LodiaControlPlane|no ControlPlane is left")
	})

	t.Run("of a Cluster that is gone", func(t *testing.T) {
		cluster, lcp, _, r, _ := readyControlPlane(t, "acts-gone")
		deleteTheCluster(t, cluster)
		deleted(t, lcp)
		logsOverThreePasses(t, r, cluster, lcp, "confirmed the deletion of the ControlPlane|", "releasing the LodiaControlPlane|the Cluster is gone")
	})

	t.Run("of another owner", func(t *testing.T) {
		ns := namespace(t)
		previous, _ := leftoverOfAnotherOwner(t, ns, "acts-foreign")
		cluster, lcp := create(t, ns, "acts-foreign")
		r := direct(t, interceptor.Funcs{})
		untilBlockMove(t, r, lcp)
		startDeletingTheCluster(t, cluster)
		deleted(t, lcp)
		logsOverThreePasses(t, r, cluster, lcp,
			fmt.Sprintf("releasing the LodiaControlPlane|ControlPlane acts-foreign is controlled by ConfigMap previous (UID %s), and the provider leaves it alone", previous.UID))
	})
}

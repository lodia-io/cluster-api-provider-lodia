// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestWhatWasAppliedIsForgottenOnceTheLodiaControlPlaneIsGone(t *testing.T) {
	key := types.NamespacedName{Namespace: "tenants", Name: "gone"}
	r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(Scheme()).Build()}
	r.lastApplies.Store(key, map[string]lastApply{"gone": {}})

	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.lastApplies.Load(key); ok {
		t.Error("the applies of a LodiaControlPlane that is gone are still remembered")
	}
}

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"testing"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func readControlPlane() *lodiav1alpha1.ControlPlane {
	at := metav1.NewTime(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	condition := func(kind string, status metav1.ConditionStatus) metav1.Condition {
		return metav1.Condition{Type: kind, Status: status, Reason: "Because", Message: "so", ObservedGeneration: 3, LastTransitionTime: at}
	}
	return &lodiav1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "ns", Name: "c", Generation: 3, ResourceVersion: "10",
			Labels:          map[string]string{clusterv1.ClusterNameLabel: "c"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "controlplane.lodia.io/v1alpha1", Kind: "LodiaControlPlane", Name: "c-cp", UID: "owner", Controller: new(true)}},
		},
		Status: lodiav1alpha1.ControlPlaneStatus{
			ObservedGeneration: new(int64(3)),
			Endpoint:           lodiav1alpha1.EndpointStatus{APIServer: lodiav1alpha1.HostPort{Host: "203.0.113.10", Port: 31443}},
			Kubernetes:         &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"},
			Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionTrue),
				condition(lodiav1alpha1.ConditionReachable, metav1.ConditionTrue),
				condition(lodiav1alpha1.ConditionProgressing, metav1.ConditionFalse),
				condition(lodiav1alpha1.ConditionAccessReady, metav1.ConditionTrue),
			},
		},
	}
}

func TestOnlyAChangeOfWhatAPassReadsOfAControlPlaneBringsAPass(t *testing.T) {
	later := metav1.NewTime(time.Date(2026, 12, 20, 12, 5, 0, 0, time.UTC))
	for name, c := range map[string]struct {
		change func(*lodiav1alpha1.ControlPlane)
		want   bool
	}{
		"nothing":             {func(*lodiav1alpha1.ControlPlane) {}, false},
		"the resourceVersion": {func(cp *lodiav1alpha1.ControlPlane) { cp.ResourceVersion = "11" }, false},
		"the message of a condition that no pass reads": {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[3].Message = "again" }, false},
		"a condition that no pass reads, added": {func(cp *lodiav1alpha1.ControlPlane) {
			cp.Status.Conditions = append(cp.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionAPIServerReady, Status: metav1.ConditionTrue, Reason: "Because", LastTransitionTime: later})
		}, false},
		"the observed generation of the status": {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.ObservedGeneration = new(int64(2)) }, false},
		"an annotation that no pass reads":      {func(cp *lodiav1alpha1.ControlPlane) { cp.Annotations = map[string]string{"example.com/note": "x"} }, false},
		"a finalizer":                           {func(cp *lodiav1alpha1.ControlPlane) { cp.Finalizers = []string{lodiav1alpha1.DatastoreFinalizer} }, false},

		"the generation":           {func(cp *lodiav1alpha1.ControlPlane) { cp.Generation = 4 }, true},
		"the deletion timestamp":   {func(cp *lodiav1alpha1.ControlPlane) { cp.DeletionTimestamp = &later }, true},
		"the label of the Cluster": {func(cp *lodiav1alpha1.ControlPlane) { delete(cp.Labels, clusterv1.ClusterNameLabel) }, true},
		"the owner references":     {func(cp *lodiav1alpha1.ControlPlane) { cp.OwnerReferences[0].BlockOwnerDeletion = new(true) }, true},
		"the confirmation of the deletion": {func(cp *lodiav1alpha1.ControlPlane) {
			cp.Annotations = map[string]string{lodiav1alpha1.DeletionConfirmedAnnotation: "true"}
		}, true},
		"the endpoint":                       {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Endpoint.APIServer.Port = 31444 }, true},
		"the version":                        {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Kubernetes.Version = "v1.35.9" }, true},
		"the version, once there is none":    {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Kubernetes = nil }, true},
		"the status of Ready":                {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[0].Status = metav1.ConditionFalse }, true},
		"the message of Ready":               {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[0].Message = "waiting" }, true},
		"the generation that Ready observed": {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[0].ObservedGeneration = 4 }, true},
		"the time Ready changed":             {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[0].LastTransitionTime = later }, true},
		"the status of Reachable":            {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[1].Status = metav1.ConditionFalse }, true},
		"the reason of Progressing":          {func(cp *lodiav1alpha1.ControlPlane) { cp.Status.Conditions[2].Reason = "Else" }, true},
		"Progressing, removed": {func(cp *lodiav1alpha1.ControlPlane) {
			cp.Status.Conditions = append(cp.Status.Conditions[:2], cp.Status.Conditions[3:]...)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			after := readControlPlane()
			c.change(after)
			got := readsChanged().Update(event.UpdateEvent{ObjectOld: readControlPlane(), ObjectNew: after})
			if got != c.want {
				t.Errorf("an update of %s brings a pass: %t, want %t", name, got, c.want)
			}
		})
	}
}

func TestACreationADeletionAndAGenericEventOfAControlPlaneBringAPass(t *testing.T) {
	p := readsChanged()
	cp := readControlPlane()
	if !p.Create(event.CreateEvent{Object: cp}) || !p.Delete(event.DeleteEvent{Object: cp}) || !p.Generic(event.GenericEvent{Object: cp}) {
		t.Error("an event that is not an update brings no pass")
	}
}

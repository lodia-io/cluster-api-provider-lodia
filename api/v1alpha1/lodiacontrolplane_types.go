// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
)

// Finalizer holds a LodiaControlPlane until its ControlPlane is gone, or, once the Cluster is gone, until the ControlPlane is confirmed for deletion.
const Finalizer = "controlplane.lodia.io/lodiacontrolplane"

// UIDAnnotation holds the UID that a LodiaControlPlane had when the provider first saw it.
// clusterctl's move and a restore keep annotations and give a copy a new UID.
// So a copy names another object's UID here, and the provider builds no control plane for it:
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L1003-L1100
const UIDAnnotation = "controlplane.lodia.io/uid"

// The reasons of Ready that are the provider's own; every other one is Lodia's or Cluster API's.
const (
	// RefusedReason: the API server refuses an object that the provider writes, or, on Deleting, a step of the deletion.
	// The message names the object and quotes the server.
	RefusedReason = "Refused"

	// ObjectsControlledElsewhereReason: an object that the provider would write exists, and another controller has it, or none.
	// The message says which, and the provider leaves it alone.
	ObjectsControlledElsewhereReason = "ObjectsControlledElsewhere"

	// ControlPlaneNotFoundReason: the ControlPlane of an initialized LodiaControlPlane is gone, and the provider does not make it again.
	ControlPlaneNotFoundReason = "ControlPlaneNotFound"

	// CopyOfAnotherObjectReason: UIDAnnotation names another object, and the provider builds nothing for this one.
	CopyOfAnotherObjectReason = "CopyOfAnotherObject"

	// EndpointMismatchReason: the Cluster's controlPlaneEndpoint is not where the API answers, so new nodes call the wrong address.
	// The message names both.
	EndpointMismatchReason = "EndpointMismatch"
)

// The reasons of Deleting that are the provider's own, beside RefusedReason.
const (
	// WaitingForControlPlaneDeletionReason: the ControlPlane is being deleted, and the message quotes Lodia once its Ready says Deleting.
	WaitingForControlPlaneDeletionReason = "WaitingForControlPlaneDeletion"

	// DeletionNotConfirmedReason: the LodiaControlPlane is being deleted, its Cluster is not, and nobody confirmed the ControlPlane by hand: the provider leaves it running.
	// The message says what to do.
	DeletionNotConfirmedReason = "DeletionNotConfirmed"

	// WaitingForOwnerReferenceReason: the LodiaControlPlane has no owner reference to its Cluster, and the provider deletes nothing without it.
	WaitingForOwnerReferenceReason = "WaitingForOwnerReference"
)

// LodiaControlPlane is the control plane of a Cluster: Lodia runs it as a ControlPlane with the Cluster's name, in its namespace.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=lodiacontrolplanes,scope=Namespaced,categories=cluster-api
// +kubebuilder:storageversion
// +kubebuilder:metadata:labels="cluster.x-k8s.io/v1beta2=v1alpha1"
// +kubebuilder:metadata:labels="clusterctl.cluster.x-k8s.io="
// +kubebuilder:metadata:annotations="kustomize.toolkit.fluxcd.io/prune=disabled"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || !has(oldSelf.status.version) || self.spec.version == oldSelf.spec.version || int(self.spec.version.split('.')[1]) >= int(oldSelf.status.version.split('.')[1])",message="the minor version cannot go below that of status.version, which the control plane runs: set that version or a newer one, or start a new cluster from a Backup",fieldPath=".spec.version"
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=".metadata.labels['cluster\\.x-k8s\\.io/cluster-name']"
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=".status.version"
// +kubebuilder:printcolumn:name="Initialized",type=boolean,JSONPath=".status.initialization.controlPlaneInitialized"
// +kubebuilder:printcolumn:name="Available",type=string,JSONPath=".status.conditions[?(@.type=='Available')].status"
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
type LodiaControlPlane struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is the standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// spec is the desired state of the control plane.
	// +required
	Spec LodiaControlPlaneSpec `json:"spec"`

	// status is what the provider reports to Cluster API.
	// +optional
	Status LodiaControlPlaneStatus `json:"status,omitzero"`
}

// LodiaControlPlaneList is a list of LodiaControlPlanes.
// +kubebuilder:object:root=true
type LodiaControlPlaneList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LodiaControlPlane `json:"items"`
}

// LodiaControlPlaneSpec is the spec of the ControlPlane without networking and paused, and with controlPlaneEndpoint.
// networking comes from the Cluster, and paused is set on the ControlPlane itself.
// +kubebuilder:validation:XValidation:rule="has(self.restoreFrom) == has(oldSelf.restoreFrom)",message="restoreFrom can be set only when the ControlPlane is created, and never removed"
type LodiaControlPlaneSpec struct {
	// version is the Kubernetes version, vMAJOR.MINOR.PATCH, any patch of a minor Lodia runs.
	// Lodia upgrades one minor at a time towards it.
	// The minor may go back to that of the ControlPlane's status.target.version, which gives up a step that has not moved the target yet, and never below it.
	// Below it, Ready says Refused, and below that of status.version the edit itself is refused.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=16
	// +kubebuilder:validation:Pattern=`^v1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	Version string `json:"version,omitempty"`

	// controlPlaneEndpoint is where the API server answers; leave it empty, since the provider fills it in.
	// +optional
	ControlPlaneEndpoint clusterv1.APIEndpoint `json:"controlPlaneEndpoint,omitempty,omitzero"`

	LodiaControlPlaneTemplateResourceSpec `json:",inline"`

	// restoreFrom starts the datastore from a Backup, whose source this control plane replaces; set only at creation.
	// The restored cluster has new CAs, so its nodes join again and old kubeconfigs stop working.
	// +optional
	RestoreFrom lodiav1alpha1.RestoreFrom `json:"restoreFrom,omitzero"`
}

// LodiaControlPlaneStatus is what the provider reports to Cluster API.
type LodiaControlPlaneStatus struct {
	// conditions are Available, Ready, RollingOut, Deleting and Paused.
	// Available is Lodia's Reachable: the API server answers, konnectivity too, and behind a Gateway the tunnel.
	// Ready is Lodia's Ready, what stops the provider, a wrong endpoint in the Cluster, or what Lodia's Progressing wants the owner to fix.
	// RollingOut is Lodia's Progressing, and True also while a change has stopped: the message says why.
	// During a deletion these three are False, and Deleting says what it waits for.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// initialization tells Cluster API that the control plane has started.
	// +optional
	Initialization LodiaControlPlaneInitializationStatus `json:"initialization,omitempty,omitzero"`

	// externalManagedControlPlane is always true: the control plane has no Machines and no Nodes.
	// +optional
	ExternalManagedControlPlane *bool `json:"externalManagedControlPlane,omitempty"`

	// version is the oldest Kubernetes version that a part of the control plane runs.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=16
	Version string `json:"version,omitempty"`

	// versions holds one entry, the same as version.
	// +optional
	// +listType=map
	// +listMapKey=version
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=100
	Versions []clusterv1.StatusVersion `json:"versions,omitempty"`
}

// LodiaControlPlaneInitializationStatus is the initialization that Cluster API reads.
// +kubebuilder:validation:MinProperties=1
type LodiaControlPlaneInitializationStatus struct {
	// controlPlaneInitialized turns true once the ControlPlane was Ready and its kubeconfig and CA are copied, and stays so.
	// +optional
	ControlPlaneInitialized *bool `json:"controlPlaneInitialized,omitempty"`
}

func (c *LodiaControlPlane) GetConditions() []metav1.Condition {
	return c.Status.Conditions
}

func (c *LodiaControlPlane) SetConditions(conditions []metav1.Condition) {
	c.Status.Conditions = conditions
}

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
)

// LodiaControlPlaneTemplate is what a ClusterClass makes LodiaControlPlanes from.
// +kubebuilder:object:root=true
// +kubebuilder:resource:path=lodiacontrolplanetemplates,scope=Namespaced,categories=cluster-api
// +kubebuilder:storageversion
// +kubebuilder:metadata:labels="cluster.x-k8s.io/v1beta2=v1alpha1"
// +kubebuilder:metadata:labels="clusterctl.cluster.x-k8s.io="
type LodiaControlPlaneTemplate struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is the standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// spec holds the template.
	// +required
	Spec LodiaControlPlaneTemplateSpec `json:"spec"`
}

// LodiaControlPlaneTemplateList is a list of LodiaControlPlaneTemplates.
// +kubebuilder:object:root=true
type LodiaControlPlaneTemplateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LodiaControlPlaneTemplate `json:"items"`
}

// LodiaControlPlaneTemplateSpec holds the template.
type LodiaControlPlaneTemplateSpec struct {
	// template is what each LodiaControlPlane is made from.
	// +required
	Template LodiaControlPlaneTemplateResource `json:"template"`
}

// LodiaControlPlaneTemplateResource is the metadata and the spec of the LodiaControlPlanes made from the template.
type LodiaControlPlaneTemplateResource struct {
	// metadata holds the labels and annotations of each LodiaControlPlane.
	// +optional
	ObjectMeta clusterv1.ObjectMeta `json:"metadata,omitempty,omitzero"`

	// spec is what each LodiaControlPlane has in its spec.
	// +required
	Spec LodiaControlPlaneTemplateResourceSpec `json:"spec"`
}

// LodiaControlPlaneTemplateResourceSpec is the spec of a LodiaControlPlane without what belongs to one cluster: version, controlPlaneEndpoint and restoreFrom.
// +kubebuilder:validation:XValidation:rule="!has(self.highAvailability) || !has(self.apiServer) || !has(self.apiServer.replicas) || self.apiServer.replicas >= 2",message="highAvailability runs at least two API servers"
// +kubebuilder:validation:XValidation:rule="!has(self.apiServer) || !has(self.apiServer.advertiseAddress) || (has(self.endpoint.gateway) || has(self.endpoint.loadBalancer) && (!has(self.endpoint.loadBalancer.host) || !isIP(self.endpoint.loadBalancer.host)))",message="apiServer.advertiseAddress is set only where apiserver-proxy runs: with endpoint.gateway, or with endpoint.loadBalancer unless its host is an IP address"
// +kubebuilder:validation:XValidation:rule="!(has(self.endpoint.gateway) || has(self.endpoint.loadBalancer) && (!has(self.endpoint.loadBalancer.host) || !isIP(self.endpoint.loadBalancer.host))) || (has(self.apiServer) && has(self.apiServer.advertiseAddress) ? has(oldSelf.apiServer) && has(oldSelf.apiServer.advertiseAddress) && oldSelf.apiServer.advertiseAddress == self.apiServer.advertiseAddress : !has(oldSelf.apiServer) || !has(oldSelf.apiServer.advertiseAddress))",message="apiServer.advertiseAddress is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.apiServer) && has(self.apiServer.certSANs) ? has(oldSelf.apiServer) && has(oldSelf.apiServer.certSANs) && oldSelf.apiServer.certSANs == self.apiServer.certSANs : !has(oldSelf.apiServer) || !has(oldSelf.apiServer.certSANs)",message="apiServer.certSANs is immutable in v1alpha1"
// +kubebuilder:validation:XValidation:rule="!(has(self.endpoint.loadBalancer) && has(self.endpoint.loadBalancer.konnectivity) && has(self.endpoint.loadBalancer.konnectivity.host) && isIP(self.endpoint.loadBalancer.konnectivity.host)) || !(has(self.apiServer) && has(self.apiServer.advertiseAddress) ? self.endpoint.loadBalancer.konnectivity.host == self.apiServer.advertiseAddress : (!has(self.endpoint.loadBalancer.host) || !isIP(self.endpoint.loadBalancer.host)) && self.endpoint.loadBalancer.konnectivity.host == '240.0.0.1')",message="endpoint.loadBalancer.konnectivity.host cannot be the advertise address, apiServer.advertiseAddress or 240.0.0.1 where apiserver-proxy runs, where the agents' own node answers on 6443 alone"
// +kubebuilder:validation:XValidation:rule="has(self.datastoreClassName) == has(oldSelf.datastoreClassName) && (!has(self.datastoreClassName) || self.datastoreClassName == oldSelf.datastoreClassName)",message="datastoreClassName is immutable in v1alpha1"
// +kubebuilder:validation:XValidation:rule="(has(self.apiServer) && has(self.apiServer.encryption) && has(self.apiServer.encryption.provider) ? self.apiServer.encryption.provider : 'secretbox') == (has(oldSelf.apiServer) && has(oldSelf.apiServer.encryption) && has(oldSelf.apiServer.encryption.provider) ? oldSelf.apiServer.encryption.provider : 'secretbox')",message="apiServer.encryption.provider is immutable, an absent one counting as secretbox: with another provider first, an API server that has not reloaded the configuration cannot read what one that has writes"
// +kubebuilder:validation:XValidation:rule="!has(self.serviceAccount) || !has(self.serviceAccount.issuer) || !has(self.apiServer) || !has(self.apiServer.authentication) || !has(self.apiServer.authentication.jwt) || !self.apiServer.authentication.jwt.exists(a, a.issuer.url == self.serviceAccount.issuer)",message="kube-apiserver refuses a JWT issuer.url equal to serviceAccount.issuer"
// +kubebuilder:validation:XValidation:rule="!has(self.controllerManager) || !has(self.controllerManager.featureGates) || self.controllerManager.featureGates.all(g, has(self.apiServer) && has(self.apiServer.featureGates) && g in self.apiServer.featureGates && self.apiServer.featureGates[g] == self.controllerManager.featureGates[g])",message="controllerManager.featureGates sets a gate that apiServer.featureGates does not set to the same value: a feature needs its gate on every component it spans, and kube-apiserver serves the APIs the controller manager reads",messageExpression="'controllerManager.featureGates sets ' + self.controllerManager.featureGates.filter(g, (!has(self.apiServer) || !has(self.apiServer.featureGates) || !(g in self.apiServer.featureGates) || self.apiServer.featureGates[g] != self.controllerManager.featureGates[g]) && !self.controllerManager.featureGates.exists(h, h < g && (!has(self.apiServer) || !has(self.apiServer.featureGates) || !(h in self.apiServer.featureGates) || self.apiServer.featureGates[h] != self.controllerManager.featureGates[h])))[0] + ', which apiServer.featureGates must set to the same value: a feature needs its gate on every component it spans, and kube-apiserver serves the APIs the controller manager reads'"
// +kubebuilder:validation:XValidation:rule="!(has(self.scheduler) && has(self.scheduler.featureGates) && 'CoordinatedLeaderElection' in self.scheduler.featureGates && self.scheduler.featureGates['CoordinatedLeaderElection']) || has(self.apiServer) && has(self.apiServer.featureGates) && 'CoordinatedLeaderElection' in self.apiServer.featureGates && self.apiServer.featureGates['CoordinatedLeaderElection']",message="CoordinatedLeaderElection on the scheduler needs it on kube-apiserver too: a component with the gate only renews a Lease that kube-apiserver's election gives it, which kube-apiserver without the gate never does, so the component never leads"
// +kubebuilder:validation:XValidation:rule="!(has(self.apiServer) && has(self.apiServer.featureGates) && 'CoordinatedLeaderElection' in self.apiServer.featureGates && self.apiServer.featureGates['CoordinatedLeaderElection']) || has(self.apiServer.extraArgs) && self.apiServer.extraArgs.exists(a, a.name == 'runtime-config' && a.value.matches('(^|,)coordination[.]k8s[.]io/v1beta1=true(,|$)') && !a.value.matches('(^|,)coordination[.]k8s[.]io/v1beta1(/leasecandidates)?=false(,|$)'))",message="CoordinatedLeaderElection on kube-apiserver needs apiServer.extraArgs' runtime-config to hold coordination.k8s.io/v1beta1=true and to turn neither it nor its leasecandidates off: kube-apiserver waits for its informer of LeaseCandidates, which that group version serves, and is never ready without it"
type LodiaControlPlaneTemplateResourceSpec struct {
	// highAvailability runs every component with more than one replica, spread by FailureTolerance, and etcd with three members.
	// +optional
	HighAvailability lodiav1alpha1.HighAvailability `json:"highAvailability,omitzero"`

	// datastoreClassName names the DatastoreClass that the cluster's own etcd is built from; absent, the default class.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	DatastoreClassName string `json:"datastoreClassName,omitempty"`

	// endpoint is how nodes, people and pods reach the API server.
	// +required
	Endpoint lodiav1alpha1.Endpoint `json:"endpoint,omitzero"`

	// apiServer configures kube-apiserver.
	// +optional
	APIServer *lodiav1alpha1.APIServer `json:"apiServer,omitempty"`

	// controllerManager configures kube-controller-manager.
	// +optional
	ControllerManager *lodiav1alpha1.Component `json:"controllerManager,omitempty"`

	// scheduler configures kube-scheduler.
	// +optional
	Scheduler *lodiav1alpha1.Scheduler `json:"scheduler,omitempty"`

	// addons configures what Lodia runs inside the cluster.
	// +optional
	Addons *lodiav1alpha1.Addons `json:"addons,omitempty"`

	// placement says where this control plane's pods run, but for etcd's, which follow the DatastoreClass's placement.
	// +optional
	Placement *lodiav1alpha1.Placement `json:"placement,omitempty"`

	// maintenance is when Lodia may roll what it starts itself: a release of its own, a patch update or an edit of the DatastoreClass.
	// An edit of spec rolls at once, and a waiting release with it.
	// +optional
	Maintenance *lodiav1alpha1.Maintenance `json:"maintenance,omitempty"`

	// health configures how Lodia protects the cluster's workloads.
	// +optional
	Health *lodiav1alpha1.Health `json:"health,omitempty"`

	// serviceAccount configures the tokens that the API server issues.
	// +optional
	ServiceAccount *lodiav1alpha1.ServiceAccount `json:"serviceAccount,omitempty"`
}

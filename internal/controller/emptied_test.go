// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

func objectsThatHoldSomething(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
	resources := func() *lodiav1alpha1.Resources {
		return &lodiav1alpha1.Resources{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}}
	}
	optionalFields(s)
	s.APIServer.Authentication = &lodiav1alpha1.Authentication{JWT: []lodiav1alpha1.JWTAuthenticator{{
		Issuer:        lodiav1alpha1.Issuer{URL: "https://people.example.com", Audiences: []string{"kubernetes"}},
		ClaimMappings: lodiav1alpha1.ClaimMappings{Username: lodiav1alpha1.PrefixedClaimOrExpression{Claim: "sub", Prefix: new("people:")}},
	}}}
	s.APIServer.Resources = resources()
	s.ControllerManager.Resources = resources()
	s.Scheduler.Resources = resources()
	s.Addons.Konnectivity = &lodiav1alpha1.Konnectivity{Agent: &lodiav1alpha1.KonnectivityAgent{Mode: "DaemonSet"}}
	s.Addons.KubeProxy = &lodiav1alpha1.KubeProxy{Enabled: new(true), Mode: "iptables", Conntrack: &lodiav1alpha1.KubeProxyConntrack{MaxPerCore: new(int32(0))}}
	s.Maintenance.AutoUpdate = &lodiav1alpha1.AutoUpdate{KubernetesVersion: new(true)}
}

func TestAnObjectThatAnEditEmptiesLeavesTheControlPlane(t *testing.T) {
	for name, edit := range map[string]struct {
		empty func(*v1alpha1.LodiaControlPlaneTemplateResourceSpec)
		drop  func(*lodiav1alpha1.ControlPlaneSpec)
	}{
		"of the spec": {
			empty: func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
				s.APIServer = &lodiav1alpha1.APIServer{}
				s.ControllerManager = &lodiav1alpha1.Component{}
				s.Scheduler = &lodiav1alpha1.Scheduler{}
				s.Addons = &lodiav1alpha1.Addons{}
				s.Placement = &lodiav1alpha1.Placement{}
				s.Maintenance = &lodiav1alpha1.Maintenance{}
				s.ServiceAccount = &lodiav1alpha1.ServiceAccount{}
			},
			drop: func(s *lodiav1alpha1.ControlPlaneSpec) {
				s.APIServer = nil
				s.ControllerManager = nil
				s.Scheduler = nil
				s.Addons = nil
				s.Placement = nil
				s.Maintenance = nil
				s.ServiceAccount = nil
			},
		},
		"within another": {
			empty: func(s *v1alpha1.LodiaControlPlaneTemplateResourceSpec) {
				s.APIServer.Authentication = &lodiav1alpha1.Authentication{}
				s.APIServer.Resources = &lodiav1alpha1.Resources{}
				s.ControllerManager.Resources = &lodiav1alpha1.Resources{}
				s.Scheduler.Resources = &lodiav1alpha1.Resources{}
				s.Addons.Konnectivity = &lodiav1alpha1.Konnectivity{}
				s.Addons.KubeProxy.Conntrack = &lodiav1alpha1.KubeProxyConntrack{}
				s.Maintenance.AutoUpdate = &lodiav1alpha1.AutoUpdate{}
			},
			drop: func(s *lodiav1alpha1.ControlPlaneSpec) {
				s.APIServer.Authentication = nil
				s.APIServer.Resources = nil
				s.ControllerManager.Resources = nil
				s.Scheduler.Resources = nil
				s.Addons.Konnectivity = nil
				s.Addons.KubeProxy.Conntrack = nil
				s.Maintenance.AutoUpdate = nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp := create(t, namespace(t), "emptied", func(_ *clusterv1.Cluster, l *v1alpha1.LodiaControlPlane) {
				objectsThatHoldSomething(&l.Spec.LodiaControlPlaneTemplateResourceSpec)
			})
			r := direct(t, interceptor.Funcs{})
			untilBlockMove(t, r, lcp)
			passes(t, r, lcp)
			cp := controlPlaneOf(cluster)
			get(t, cp)
			want := cp.Spec.DeepCopy()
			want.Version = "v1.35.9"
			edit.drop(want)

			updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) {
				l.Spec.Version = "v1.35.9"
				edit.empty(&l.Spec.LodiaControlPlaneTemplateResourceSpec)
			})
			passes(t, r, lcp)

			get(t, cp)
			if diff := cmp.Diff(*want, cp.Spec); diff != "" {
				get(t, lcp)
				t.Errorf("ControlPlane spec (-want +got):\n%s\nReady: %+v", diff, condition(lcp, clusterv1.ReadyCondition))
			}
		})
	}
}

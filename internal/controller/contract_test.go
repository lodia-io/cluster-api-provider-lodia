// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	clusterctlv1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

func TestAClusterGetsItsControlPlaneAndTheContract(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "alpha")

	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	if !metav1.IsControlledBy(cp, lcp) || !blocksOwnerDeletion(cp) || cp.Labels[clusterv1.ClusterNameLabel] != "alpha" {
		t.Errorf("ControlPlane owners %v, labels %v", cp.OwnerReferences, cp.Labels)
	}
	want := lodiav1alpha1.ControlPlaneSpec{
		Version:            "v1.35.8",
		DatastoreClassName: lcp.Spec.DatastoreClassName,
		Endpoint:           lcp.Spec.Endpoint,
		APIServer:          lcp.Spec.APIServer,
		Placement:          lcp.Spec.Placement,
		Maintenance:        lcp.Spec.Maintenance,
		Health:             lcp.Spec.Health,
		Networking: lodiav1alpha1.Networking{
			ServiceCIDRs:  []lodiav1alpha1.CIDR{"10.128.0.0/12"},
			PodCIDRs:      []lodiav1alpha1.CIDR{"192.168.0.0/16"},
			ClusterDomain: "tenant.local",
		},
	}
	if diff := cmp.Diff(want, cp.Spec); diff != "" {
		t.Errorf("ControlPlane spec (-want +got):\n%s", diff)
	}

	setReady(t, cp)
	issued := lodiaSecrets(t, cluster, ownedBy(cp))

	eventually(t, func() error {
		get(t, lcp)
		switch {
		case lcp.Spec.ControlPlaneEndpoint != clusterv1.APIEndpoint{Host: "203.0.113.10", Port: 31443}:
			return fmt.Errorf("endpoint %+v", lcp.Spec.ControlPlaneEndpoint)
		case lcp.Status.Initialization.ControlPlaneInitialized == nil || !*lcp.Status.Initialization.ControlPlaneInitialized:
			return errors.New("not initialized")
		case !meta.IsStatusConditionTrue(lcp.Status.Conditions, clusterv1.AvailableCondition):
			return fmt.Errorf("conditions %+v", lcp.Status.Conditions)
		case lcp.Status.Version != "v1.35.8" || len(lcp.Status.Versions) != 1 || lcp.Status.Versions[0].Version != "v1.35.8":
			return fmt.Errorf("version %q, versions %+v", lcp.Status.Version, lcp.Status.Versions)
		}
		return ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, "")
	})
	mirrored(t, meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.AvailableCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReachable))
	mirrored(t, meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.ReadyCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady))
	if lcp.Status.ExternalManagedControlPlane == nil || !*lcp.Status.ExternalManagedControlPlane {
		t.Error("externalManagedControlPlane is not true")
	}
	if _, ok := lcp.Annotations[clusterctlv1.BlockMoveAnnotation]; !ok {
		t.Errorf("annotations %v lack %s", lcp.Annotations, clusterctlv1.BlockMoveAnnotation)
	}

	admin := &corev1.Secret{}
	if err := k8s.Get(t.Context(), client.ObjectKey{Namespace: cluster.Namespace, Name: lodiav1alpha1.AdminKubeconfigSecret.Name(cluster.Name)}, admin); err != nil {
		t.Fatal(err)
	}
	for purpose, data := range map[secret.Purpose]map[string][]byte{
		secret.Kubeconfig: {secret.KubeconfigDataName: admin.Data[lodiav1alpha1.KubeconfigKey]},
		secret.ClusterCA:  {secret.TLSCrtDataName: issued.cert},
	} {
		s := secretOf(cluster, purpose)
		eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(s), s) })
		if s.Type != clusterv1.ClusterSecretType || s.Labels[clusterv1.ClusterNameLabel] != "alpha" || !metav1.IsControlledBy(s, lcp) || !blocksOwnerDeletion(s) {
			t.Errorf("%s: type %s, labels %v, owners %v", s.Name, s.Type, s.Labels, s.OwnerReferences)
		}
		if diff := cmp.Diff(data, s.Data); diff != "" {
			t.Errorf("%s data (-want +got):\n%s", s.Name, diff)
		}
	}

	written := &corev1.SecretList{}
	if err := k8s.List(t.Context(), written, client.InNamespace(cluster.Namespace)); err != nil {
		t.Fatal(err)
	}
	for _, s := range written.Items {
		if !metav1.IsControlledBy(&s, lcp) {
			continue
		}
		for key, value := range s.Data {
			if key == secret.TLSKeyDataName || bytes.Contains(value, []byte("PRIVATE KEY")) || bytes.Contains(value, issued.key) {
				t.Errorf("Secret %s holds a private key under %s", s.Name, key)
			}
		}
	}
}

func blocksOwnerDeletion(obj client.Object) bool {
	owner := metav1.GetControllerOf(obj)
	return owner != nil && owner.BlockOwnerDeletion != nil && *owner.BlockOwnerDeletion
}

func mirrored(t *testing.T, got, want *metav1.Condition) {
	t.Helper()
	if got == nil || want == nil {
		t.Fatalf("condition %+v, source %+v", got, want)
	}
	if diff := cmp.Diff(want, got, cmpopts.IgnoreFields(metav1.Condition{}, "Type", "ObservedGeneration", "LastTransitionTime")); diff != "" {
		t.Errorf("%s does not mirror %s (-source +got):\n%s", got.Type, want.Type, diff)
	}
}

func TestEveryOptionalFieldReachesTheControlPlane(t *testing.T) {
	for name, mutate := range everyOptionalField {
		t.Run(name, func(t *testing.T) {
			cluster, lcp := create(t, namespace(t), "full", func(_ *clusterv1.Cluster, l *v1alpha1.LodiaControlPlane) {
				mutate(&l.Spec.LodiaControlPlaneTemplateResourceSpec)
				l.Spec.RestoreFrom = lodiav1alpha1.RestoreFrom{BackupRef: lodiav1alpha1.LocalReference{Name: "backup"}, Release: lodiav1alpha1.RestoreReleased}
			})
			r := direct(t, interceptor.Funcs{})
			untilBlockMove(t, r, lcp)
			passes(t, r, lcp)
			get(t, lcp)
			cp := controlPlaneOf(cluster)
			get(t, cp)
			want := lodiav1alpha1.ControlPlaneSpec{
				Version:            lcp.Spec.Version,
				HighAvailability:   lcp.Spec.HighAvailability,
				DatastoreClassName: lcp.Spec.DatastoreClassName,
				Endpoint:           lcp.Spec.Endpoint,
				APIServer:          lcp.Spec.APIServer,
				ControllerManager:  lcp.Spec.ControllerManager,
				Scheduler:          lcp.Spec.Scheduler,
				Addons:             lcp.Spec.Addons,
				Placement:          lcp.Spec.Placement,
				Maintenance:        lcp.Spec.Maintenance,
				Health:             lcp.Spec.Health,
				ServiceAccount:     lcp.Spec.ServiceAccount,
				RestoreFrom:        lcp.Spec.RestoreFrom,
				Networking: lodiav1alpha1.Networking{
					ServiceCIDRs:  []lodiav1alpha1.CIDR{"10.128.0.0/12"},
					PodCIDRs:      []lodiav1alpha1.CIDR{"192.168.0.0/16"},
					ClusterDomain: "tenant.local",
				},
			}
			if diff := cmp.Diff(want, cp.Spec); diff != "" {
				t.Errorf("ControlPlane spec (-want +got):\n%s", diff)
			}

			updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Placement = nil; l.Spec.ServiceAccount = nil })
			passes(t, r, lcp)
			get(t, cp)
			if cp.Spec.Placement != nil || cp.Spec.ServiceAccount != nil {
				t.Errorf("removed fields stayed: placement %+v, service account %+v", cp.Spec.Placement, cp.Spec.ServiceAccount)
			}
		})
	}
}

func TestAnUnsetHighAvailabilityDatastoreOrRestoreFromStaysOutOfTheControlPlane(t *testing.T) {
	ns := namespace(t)
	cluster := &clusterv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "unset"},
		Spec: clusterv1.ClusterSpec{ClusterNetwork: clusterv1.ClusterNetwork{
			Services: clusterv1.NetworkRanges{CIDRBlocks: []string{"10.128.0.0/12"}},
			Pods:     clusterv1.NetworkRanges{CIDRBlocks: []string{"192.168.0.0/16"}},
		}},
	}
	if err := k8s.Create(t.Context(), cluster); err != nil {
		t.Fatal(err)
	}
	manifest := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"version": "v1.35.8", "endpoint": map[string]any{"nodePort": map[string]any{}}},
	}}
	manifest.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind("LodiaControlPlane"))
	manifest.SetNamespace(ns)
	manifest.SetName("unset-cp")
	manifest.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: clusterv1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}})
	if err := k8s.Create(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	lcp := &v1alpha1.LodiaControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "unset-cp"}}
	var applied map[string]any
	r := direct(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if isControlPlaneApply(obj) {
				raw, err := json.Marshal(obj)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(raw, &applied); err != nil {
					return err
				}
			}
			return c.Apply(ctx, obj, opts...)
		},
	})
	untilBlockMove(t, r, lcp)
	err := pass(t.Context(), r, lcp)
	spec, ok := applied["spec"].(map[string]any)
	if !ok {
		t.Fatalf("no ControlPlane was applied: %v", err)
	}
	for _, name := range []string{"highAvailability", "datastoreClassName", "restoreFrom"} {
		if value, ok := spec[name]; ok {
			t.Errorf("the ControlPlane's spec.%s is %v, which Lodia's has() reads as set", name, value)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestALoadBalancersAnnotationsSourceRangesAndKonnectivitysAnnotationsChangeOnALivingControlPlane(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "balanced", func(_ *clusterv1.Cluster, l *v1alpha1.LodiaControlPlane) {
		l.Spec.Endpoint = lodiav1alpha1.Endpoint{LoadBalancer: &lodiav1alpha1.LoadBalancerEndpoint{
			Host:                     "203.0.113.20",
			LoadBalancerClass:        "example.com/balancer",
			LoadBalancerSourceRanges: []lodiav1alpha1.CIDR{"198.51.100.0/24", "192.0.2.0/24"},
			Annotations:              map[string]string{"example.com/address": "203.0.113.21", "example.com/dropped": "yes"},
			Konnectivity: &lodiav1alpha1.KonnectivityLoadBalancer{
				Host:        "203.0.113.22",
				Annotations: map[string]string{"example.com/address": "203.0.113.23", "example.com/dropped": "yes"},
			},
		}}
	})
	r := direct(t, interceptor.Funcs{})
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)

	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) {
		l.Spec.Endpoint.LoadBalancer.LoadBalancerSourceRanges = []lodiav1alpha1.CIDR{"198.51.100.0/25"}
		l.Spec.Endpoint.LoadBalancer.Annotations = map[string]string{"example.com/address": "203.0.113.20"}
		l.Spec.Endpoint.LoadBalancer.Konnectivity.Annotations = map[string]string{"example.com/address": "203.0.113.22"}
	})
	passes(t, r, lcp)
	cp := controlPlaneOf(cluster)
	get(t, cp)
	if diff := cmp.Diff(lcp.Spec.Endpoint, cp.Spec.Endpoint); diff != "" {
		t.Errorf("ControlPlane endpoint (-LodiaControlPlane +ControlPlane):\n%s", diff)
	}

	const immutable = "endpoint is immutable in v1alpha1 but for loadBalancer.annotations, loadBalancer.loadBalancerSourceRanges and loadBalancer.konnectivity.annotations"
	for name, move := range map[string]func(*v1alpha1.LodiaControlPlane){
		"endpoint.loadBalancer.host":              func(l *v1alpha1.LodiaControlPlane) { l.Spec.Endpoint.LoadBalancer.Host = "203.0.113.30" },
		"endpoint.loadBalancer.konnectivity.host": func(l *v1alpha1.LodiaControlPlane) { l.Spec.Endpoint.LoadBalancer.Konnectivity.Host = "203.0.113.31" },
	} {
		moved := lcp.DeepCopy()
		move(moved)
		err := k8s.Patch(t.Context(), moved, client.MergeFrom(lcp))
		if !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), immutable) {
			t.Errorf("changing %s returned %v", name, err)
		}
	}
}

func TestTheProviderLeavesLodiasBreakGlassPauseAlone(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "break-glass")
	before := cp.DeepCopy()
	cp.Spec.Paused = new(true)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before), client.FieldOwner("operator")); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	get(t, cp)
	if cp.Spec.Paused == nil || !*cp.Spec.Paused {
		t.Error("the provider reverted spec.paused, which only an operator sets")
	}
}

func TestTheProviderLeavesLodiasKeepSnapshotsAnnotationAlone(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "keep-snapshots")
	before := cp.DeepCopy()
	metav1.SetMetaDataAnnotation(&cp.ObjectMeta, lodiav1alpha1.KeepSnapshotsAnnotation, "true")
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before), client.FieldOwner("person")); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	get(t, cp)
	if got := cp.Annotations[lodiav1alpha1.KeepSnapshotsAnnotation]; got != "true" {
		t.Errorf("%s is %q, want it kept", lodiav1alpha1.KeepSnapshotsAnnotation, got)
	}
}

func TestAnEditOfAFieldTheProviderOwnsIsReverted(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "edited")
	before := cp.DeepCopy()
	cp.Spec.Version = "v1.35.9"
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, cp)
	if cp.Spec.Version != "v1.35.8" {
		t.Errorf("version %s, want it reverted", cp.Spec.Version)
	}
}

func TestCABPKAcceptsTheCASecretWithoutAKey(t *testing.T) {
	cluster, _, _, _, issued := readyControlPlane(t, "rho")
	copied := secretOf(cluster, secret.ClusterCA)
	get(t, copied)
	if _, ok := copied.Data[secret.TLSKeyDataName]; ok {
		t.Fatalf("%s holds %s", copied.Name, secret.TLSKeyDataName)
	}

	certificates := secret.NewCertificatesForWorker("")
	if err := certificates.Lookup(t.Context(), k8s, client.ObjectKeyFromObject(cluster)); err != nil {
		t.Fatal(err)
	}
	if err := certificates.EnsureAllExist(); err != nil {
		t.Fatal(err)
	}
	ca := certificates.GetByPurpose(secret.ClusterCA)
	hashes, err := ca.Hashes()
	if err != nil || len(hashes) != 1 || !bytes.Equal(ca.KeyPair.Cert, issued.cert) {
		t.Errorf("hashes %v, %v; certificate %s", hashes, err, ca.KeyPair.Cert)
	}
}

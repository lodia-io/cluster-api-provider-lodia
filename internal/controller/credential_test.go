// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

func setAccessReady(t *testing.T, cp *lodiav1alpha1.ControlPlane, status metav1.ConditionStatus, reason string) {
	t.Helper()
	get(t, cp)
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
		Type: lodiav1alpha1.ConditionAccessReady, Status: status, Reason: reason, ObservedGeneration: cp.Generation,
	})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
}

func providersCredential(t *testing.T, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane) error {
	t.Helper()
	credential := credentialOf(cluster)
	if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(credential), credential); err != nil {
		return err
	}
	if credential.Spec == nil || credential.Spec.Access != lodiav1alpha1.ComponentAccessClusterAdmin {
		return fmt.Errorf("spec %+v", credential.Spec)
	}
	if credential.Labels[clusterv1.ClusterNameLabel] != cluster.Name || !metav1.IsControlledBy(credential, lcp) || !blocksOwnerDeletion(credential) {
		return fmt.Errorf("labels %v, owners %v", credential.Labels, credential.OwnerReferences)
	}
	return nil
}

func TestNoCredentialIsMadeUnlessAccessReadyIsTrueAtAnyGeneration(t *testing.T) {
	cluster, lcp, cp, r := createdControlPlane(t, "early")
	passes(t, r, lcp)
	absent(t, credentialOf(cluster))
	for _, status := range []metav1.ConditionStatus{metav1.ConditionFalse, metav1.ConditionUnknown} {
		setAccessReady(t, cp, status, lodiav1alpha1.ReasonWaitingForAPIServer)
		passes(t, r, lcp)
		absent(t, credentialOf(cluster))
	}

	setAccessReady(t, cp, metav1.ConditionTrue, lodiav1alpha1.ReasonBound)
	meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionAccessReady).ObservedGeneration--
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	if err := providersCredential(t, cluster, lcp); err != nil {
		t.Error(err)
	}
}

func TestAccessReadyTurningTrueBringsTheCredentialWithoutAResync(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "turns")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	setAccessReady(t, cp, metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForAPIServer)
	settled(t, lcp)
	absent(t, credentialOf(cluster))

	setAccessReady(t, cp, metav1.ConditionTrue, lodiav1alpha1.ReasonBound)
	eventually(t, func() error { return providersCredential(t, cluster, lcp) })
}

func TestACredentialThatAnotherHoldsIsLeftAloneAndReportedBesideAHeldCopy(t *testing.T) {
	for name, held := range map[string]struct {
		controlled bool
		message    string
	}{
		"controlled by another": {true, "ComponentCredential held.cluster-api is controlled by ConfigMap another (uid "},
		"without a controller":  {false, "ComponentCredential held.cluster-api exists without a controller"},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, r := createdControlPlane(t, "held")
			setReady(t, cp)
			lodiaSecrets(t, cluster, ownedBy(cp))
			foreign := credentialOf(cluster)
			foreign.Spec = &lodiav1alpha1.ComponentCredentialSpec{}
			if held.controlled {
				another := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: "another"}}
				if err := k8s.Create(t.Context(), another); err != nil {
					t.Fatal(err)
				}
				foreign.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(another, corev1.SchemeGroupVersion.WithKind("ConfigMap"))}
			}
			if err := k8s.Create(t.Context(), foreign); err != nil {
				t.Fatal(err)
			}
			created := foreign.ResourceVersion

			if err := pass(t.Context(), r, lcp); err == nil {
				t.Fatal("the pass returned no error")
			}
			get(t, lcp)
			if err := ready(lcp, metav1.ConditionFalse, v1alpha1.ObjectsControlledElsewhereReason, held.message); err != nil {
				t.Error(err)
			}
			if initialized := lcp.Status.Initialization.ControlPlaneInitialized; initialized == nil || !*initialized {
				t.Error("the cluster is not initialized")
			}
			get(t, foreign)
			if foreign.ResourceVersion != created {
				t.Errorf("the credential changed: spec %+v, labels %v, owners %v", foreign.Spec, foreign.Labels, foreign.OwnerReferences)
			}
			get(t, secretOf(cluster, secret.ClusterCA))

			kubeconfig := secretOf(cluster, secret.Kubeconfig)
			get(t, kubeconfig)
			kubeconfig.OwnerReferences = nil
			if err := k8s.Update(t.Context(), kubeconfig); err != nil {
				t.Fatal(err)
			}
			if err := pass(t.Context(), r, lcp); err == nil {
				t.Fatal("the pass returned no error")
			}
			get(t, lcp)
			for _, message := range []string{held.message, "Secret held-kubeconfig exists without a controller"} {
				if err := ready(lcp, metav1.ConditionFalse, v1alpha1.ObjectsControlledElsewhereReason, message); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestAFailureOnTheCredentialDoesNotStopTheCopies(t *testing.T) {
	cluster, lcp, cp, _ := createdControlPlane(t, "apart")
	setReady(t, cp)
	lodiaSecrets(t, cluster, ownedBy(cp))
	credentialErr, copyErr := errors.New("the credential's write failed"), errors.New("the CA write failed")
	failCopy := false
	failing := direct(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			switch {
			case isCredentialApply(obj):
				return credentialErr
			case failCopy && isSecretApply(obj, "apart-ca"):
				return copyErr
			}
			return c.Apply(ctx, obj, opts...)
		},
	})

	if err := pass(t.Context(), failing, lcp); !errors.Is(err, credentialErr) {
		t.Fatalf("the pass returned %v", err)
	}
	get(t, secretOf(cluster, secret.Kubeconfig))
	get(t, secretOf(cluster, secret.ClusterCA))

	failCopy = true
	if err := pass(t.Context(), failing, lcp); !errors.Is(err, credentialErr) || !errors.Is(err, copyErr) {
		t.Fatalf("the pass returned %v, want both errors", err)
	}
}

func TestADeletedCredentialIsAppliedAgainWithoutAResync(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "again")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	setReady(t, cp)
	eventually(t, func() error { return providersCredential(t, cluster, lcp) })
	settled(t, lcp)

	deleted := credentialOf(cluster)
	get(t, deleted)
	if err := k8s.Delete(t.Context(), deleted); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		if err := providersCredential(t, cluster, lcp); err != nil {
			return err
		}
		anew := credentialOf(cluster)
		get(t, anew)
		if anew.UID == deleted.UID {
			return errors.New("the deleted one is still there")
		}
		return nil
	})
}

func TestTheKubeconfigIsTheValueOfTheCredentialsSecretByteForByte(t *testing.T) {
	cluster, lcp, _, r, _ := readyControlPlane(t, "bytes")
	source := credentialSecretOf(cluster)
	get(t, source)
	value := "\xffnot a kubeconfig\r\n\x00"
	source.Data = map[string][]byte{lodiav1alpha1.ValueKey: []byte(value), lodiav1alpha1.KubeconfigKey: []byte("the mounted form")}
	if err := k8s.Update(t.Context(), source); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	copied := secretOf(cluster, secret.Kubeconfig)
	get(t, copied)
	if got := string(copied.Data[secret.KubeconfigDataName]); got != value {
		t.Errorf("the copy is %q, want %q", got, value)
	}
}

func TestOnlyAChangeOfItsOwnCredentialsGenerationStartsAPass(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "quiet")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	setReady(t, cp)
	lodiaSecrets(t, cluster, ownedBy(cp))
	copied := secretOf(cluster, secret.Kubeconfig)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(copied), copied) })
	settled(t, lcp)
	get(t, copied)
	copied.Data[secret.KubeconfigDataName] = []byte("edited, and repaired by the next pass")
	if err := k8s.Update(t.Context(), copied); err != nil {
		t.Fatal(err)
	}

	credential := credentialOf(cluster)
	get(t, credential)
	meta.SetStatusCondition(&credential.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonIssued})
	if err := k8s.Status().Update(t.Context(), credential); err != nil {
		t.Fatal(err)
	}
	others := credentialOf(cluster)
	others.Name = "quiet.autoscaler"
	others.Spec = &lodiav1alpha1.ComponentCredentialSpec{}
	if err := k8s.Create(t.Context(), others); err != nil {
		t.Fatal(err)
	}
	edited := copied.ResourceVersion
	consistently(t, func() error {
		get(t, copied)
		if copied.ResourceVersion != edited {
			return errors.New("a change of the credential's status alone, or another component's credential, started a pass")
		}
		return nil
	})

	credential.Spec.Access = ""
	if err := k8s.Update(t.Context(), credential); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		get(t, copied)
		if copied.ResourceVersion == edited {
			return errors.New("a change of the credential's spec started no pass")
		}
		return providersCredential(t, cluster, lcp)
	})
}

func TestAPausedADeletingOrALostClusterGetsNoCredential(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane){
		"paused": func(t *testing.T, cluster *clusterv1.Cluster, _ *v1alpha1.LodiaControlPlane, _ *lodiav1alpha1.ControlPlane) {
			paused := cluster.DeepCopy()
			paused.Spec.Paused = new(true)
			if err := k8s.Patch(t.Context(), paused, client.MergeFrom(cluster)); err != nil {
				t.Fatal(err)
			}
		},
		"deleting": func(t *testing.T, cluster *clusterv1.Cluster, lcp *v1alpha1.LodiaControlPlane, cp *lodiav1alpha1.ControlPlane) {
			get(t, cp)
			before := cp.DeepCopy()
			cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
			if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}
			startDeletingTheCluster(t, cluster)
			if err := k8s.Delete(t.Context(), lcp); err != nil {
				t.Fatal(err)
			}
		},
		"lost": func(t *testing.T, _ *clusterv1.Cluster, _ *v1alpha1.LodiaControlPlane, cp *lodiav1alpha1.ControlPlane) {
			if err := confirmedDelete(t.Context(), cp); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, cp, r, _ := readyControlPlane(t, "stopped")
			stop(t, cluster, lcp, cp)
			if err := k8s.Delete(t.Context(), credentialOf(cluster)); err != nil {
				t.Fatal(err)
			}

			for range 2 {
				passes(t, r, lcp)
			}
			absent(t, credentialOf(cluster))
		})
	}
}

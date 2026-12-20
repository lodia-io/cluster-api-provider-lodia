// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

type traffic struct {
	applies map[string]int
	reads   map[string]int
}

func (n *traffic) reset() {
	n.applies, n.reads = map[string]int{}, map[string]int{}
}

func appliedObject(obj runtime.ApplyConfiguration) string {
	if s, ok := obj.(*corev1ac.SecretApplyConfiguration); ok {
		return "Secret " + *s.Name
	}
	if u, ok := obj.(interface{ GetKind() string }); ok {
		return u.GetKind()
	}
	return fmt.Sprintf("%T", obj)
}

func counting(t *testing.T) (*controller.Reconciler, *traffic) {
	t.Helper()
	n := &traffic{}
	n.reset()
	r := direct(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			n.applies[appliedObject(obj)]++
			return c.Apply(ctx, obj, opts...)
		},
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				n.reads[key.Name]++
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	return r, n
}

func countedControlPlane(t *testing.T, name string) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane, *controller.Reconciler, *traffic) {
	t.Helper()
	cluster, lcp := create(t, namespace(t), name)
	r, n := counting(t)
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)
	cp := controlPlaneOf(cluster)
	get(t, cp)
	setReady(t, cp)
	lodiaSecrets(t, cluster, ownedBy(cp))
	passes(t, r, lcp)
	get(t, lcp)
	initialized(t, lcp)
	passes(t, r, lcp)
	n.reset()
	return cluster, lcp, cp, r, n
}

func TestStatusWritesThatChangeNothingTheProviderReportsBringNoApply(t *testing.T) {
	cluster, lcp, cp, r, n := countedControlPlane(t, "quiet")

	for i := range 30 {
		get(t, cp)
		meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
			Type: lodiav1alpha1.ConditionAccessReady, Status: metav1.ConditionTrue, Reason: "Probing",
			Message: fmt.Sprintf("write %d", i), ObservedGeneration: cp.Generation,
		})
		if err := k8s.Status().Update(t.Context(), cp); err != nil {
			t.Fatal(err)
		}
		passes(t, r, lcp)
	}

	if len(n.applies) != 0 {
		t.Errorf("applies: %v", n.applies)
	}
	for _, source := range []string{credentialSecretOf(cluster).Name, lodiav1alpha1.CABundleSecret.Name(cluster.Name)} {
		if n.reads[source] != 0 {
			t.Errorf("%s was read %d times past the cache", source, n.reads[source])
		}
	}
	for _, purpose := range []secret.Purpose{secret.Kubeconfig, secret.ClusterCA} {
		if name := secretOf(cluster, purpose).Name; n.reads[name] != 30 {
			t.Errorf("%s was read %d times, want once in each of the 30 passes", name, n.reads[name])
		}
	}
	get(t, lcp)
	initialized(t, lcp)
}

func TestALabelOfSomebodyElseOnACopyBringsOneApplyAtTheNextPass(t *testing.T) {
	cluster, lcp, _, r, n := countedControlPlane(t, "labelled")
	copied := secretOf(cluster, secret.Kubeconfig)
	get(t, copied)
	copied.Labels = map[string]string{"example.com/team": "ops"}
	if err := k8s.Update(t.Context(), copied); err != nil {
		t.Fatal(err)
	}

	passes(t, r, lcp)
	want := "Secret " + copied.Name
	if n.applies[want] != 1 || len(n.applies) != 1 {
		t.Errorf("applies after the label: %v, want one of %s", n.applies, want)
	}
	passes(t, r, lcp)
	if n.applies[want] != 1 || len(n.applies) != 1 {
		t.Errorf("applies after the next pass: %v, want no more", n.applies)
	}
	get(t, copied)
	if copied.Labels["example.com/team"] != "ops" {
		t.Errorf("the label of somebody else is gone: %v", copied.Labels)
	}
}

func TestADeletedCopyIsMadeAgain(t *testing.T) {
	for _, purpose := range []secret.Purpose{secret.Kubeconfig, secret.ClusterCA} {
		t.Run(string(purpose), func(t *testing.T) {
			cluster, lcp, _, r, n := countedControlPlane(t, "deleted-"+string(purpose))
			copied := secretOf(cluster, purpose)
			get(t, copied)
			deleted := copied.UID
			if err := k8s.Delete(t.Context(), copied); err != nil {
				t.Fatal(err)
			}

			passes(t, r, lcp)
			get(t, copied)
			if copied.UID == deleted {
				t.Error("the deleted copy is still there")
			}
			if want := "Secret " + copied.Name; n.applies[want] != 1 || len(n.applies) != 1 {
				t.Errorf("applies: %v, want one of %s", n.applies, want)
			}
			get(t, lcp)
			initialized(t, lcp)
		})
	}
}

func TestAChangedSourceIsCopied(t *testing.T) {
	for _, c := range []struct {
		name         string
		source       func(*clusterv1.Cluster) string
		key, copyKey string
		copy         secret.Purpose
	}{
		{"the CA bundle", func(cl *clusterv1.Cluster) string { return lodiav1alpha1.CABundleSecret.Name(cl.Name) }, lodiav1alpha1.CACertKey, secret.TLSCrtDataName, secret.ClusterCA},
		{"the credential's Secret", func(cl *clusterv1.Cluster) string { return credentialSecretOf(cl).Name }, lodiav1alpha1.ValueKey, secret.KubeconfigDataName, secret.Kubeconfig},
	} {
		t.Run(c.name, func(t *testing.T) {
			cluster, lcp, _, r, n := countedControlPlane(t, "renewed-"+string(c.copy))
			source := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: c.source(cluster)}}
			get(t, source)
			renewed := []byte("renewed " + source.Name)
			source.Data[c.key] = renewed
			if err := k8s.Update(t.Context(), source); err != nil {
				t.Fatal(err)
			}

			passes(t, r, lcp)
			copied := secretOf(cluster, c.copy)
			get(t, copied)
			if !bytes.Equal(copied.Data[c.copyKey], renewed) {
				t.Errorf("%s holds %.40q", copied.Name, copied.Data[c.copyKey])
			}
			if want := "Secret " + copied.Name; n.applies[want] != 1 || len(n.applies) != 1 {
				t.Errorf("applies: %v, want one of %s", n.applies, want)
			}
		})
	}
}

func TestAnEditOfWhatTheProviderAppliedToTheControlPlaneIsPutBack(t *testing.T) {
	for name, c := range map[string]struct {
		slug string
		edit func(*lodiav1alpha1.ControlPlane)
		held func(*lodiav1alpha1.ControlPlane) error
	}{
		"a field of the spec": {
			"spec",
			func(cp *lodiav1alpha1.ControlPlane) { cp.Spec.Version = "v1.35.9" },
			func(cp *lodiav1alpha1.ControlPlane) error {
				if cp.Spec.Version != "v1.35.8" {
					return fmt.Errorf("version %s", cp.Spec.Version)
				}
				return nil
			},
		},
		"the label of the Cluster": {
			"label",
			func(cp *lodiav1alpha1.ControlPlane) { delete(cp.Labels, clusterv1.ClusterNameLabel) },
			func(cp *lodiav1alpha1.ControlPlane) error {
				if cp.Labels[clusterv1.ClusterNameLabel] != cp.Name {
					return fmt.Errorf("labels %v", cp.Labels)
				}
				return nil
			},
		},
		"blockOwnerDeletion of the owner reference": {
			"owner",
			func(cp *lodiav1alpha1.ControlPlane) { cp.OwnerReferences[0].BlockOwnerDeletion = new(false) },
			func(cp *lodiav1alpha1.ControlPlane) error {
				if b := cp.OwnerReferences[0].BlockOwnerDeletion; b == nil || !*b {
					return fmt.Errorf("owner references %v", cp.OwnerReferences)
				}
				return nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, lcp, cp, r, n := countedControlPlane(t, "put-back-"+c.slug)
			get(t, cp)
			before := cp.DeepCopy()
			c.edit(cp)
			if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}

			passes(t, r, lcp)
			get(t, cp)
			if err := c.held(cp); err != nil {
				t.Error(err)
			}
			if n.applies["ControlPlane"] != 1 {
				t.Errorf("applies: %v, want one of the ControlPlane", n.applies)
			}
		})
	}
}

func TestAPredecessorsSourceIsNotTakenForOneAlreadyCopied(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "successor")
	r, n := counting(t)
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)
	predecessor := controlPlaneOf(cluster)
	get(t, predecessor)
	lodiaSecrets(t, cluster, ownedBy(predecessor))
	passes(t, r, lcp)
	get(t, secretOf(cluster, secret.Kubeconfig))
	get(t, secretOf(cluster, secret.ClusterCA))

	if err := confirmedDelete(t.Context(), predecessor); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	successor := controlPlaneOf(cluster)
	get(t, successor)
	if successor.UID == predecessor.UID {
		t.Fatal("no ControlPlane was made after the predecessor")
	}
	setReady(t, successor)
	n.reset()

	passes(t, r, lcp)
	get(t, lcp)
	if i := lcp.Status.Initialization.ControlPlaneInitialized; i != nil {
		t.Errorf("initialized from the Secrets of a predecessor: %+v", lcp.Status)
	}
	if n.reads[credentialSecretOf(cluster).Name] == 0 || n.reads[lodiav1alpha1.CABundleSecret.Name(cluster.Name)] == 0 {
		t.Errorf("the sources were not read past the cache: %v", n.reads)
	}
}

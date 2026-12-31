// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/clientcmd"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestAFailureOnOneSecretDoesNotStopTheOther(t *testing.T) {
	cluster, lcp, cp, _ := createdControlPlane(t, "chi")
	lodiaSecrets(t, cluster, ownedBy(cp))

	kubeconfigErr, caErr := errors.New("the kubeconfig write failed"), errors.New("the CA write failed")
	failing := map[string]error{"chi-kubeconfig": kubeconfigErr}
	failures := interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			for name, err := range failing {
				if isSecretApply(obj, name) {
					return err
				}
			}
			return c.Apply(ctx, obj, opts...)
		},
	}
	if err := pass(t.Context(), direct(t, failures), lcp); !errors.Is(err, kubeconfigErr) {
		t.Fatalf("the pass returned %v", err)
	}
	absent(t, secretOf(cluster, secret.Kubeconfig))
	get(t, secretOf(cluster, secret.ClusterCA))

	failing["chi-ca"] = caErr
	err := pass(t.Context(), direct(t, failures), lcp)
	if !errors.Is(err, kubeconfigErr) || !errors.Is(err, caErr) {
		t.Fatalf("the pass returned %v, want both errors", err)
	}
}

func unavailableSecret(name string) func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if key.Name == name {
			return apierrors.NewServiceUnavailable("the API server is restarting")
		}
		return c.Get(ctx, key, obj, opts...)
	}
}

func TestATransientReadOfASourceSecretIsReturned(t *testing.T) {
	cluster, lcp, _, r, issued := readyControlPlane(t, "source-read")
	source := credentialSecretOf(cluster)
	get(t, source)
	kubeconfig := source.Data[lodiav1alpha1.ValueKey]
	source.Data[lodiav1alpha1.ValueKey] = []byte("a renewed kubeconfig")
	source.Data[lodiav1alpha1.CACertKey] = []byte("a renewed CA")
	if err := k8s.Update(t.Context(), source); err != nil {
		t.Fatal(err)
	}

	r.APIReader = direct(t, interceptor.Funcs{Get: unavailableSecret(source.Name)}).APIReader
	if err := pass(t.Context(), r, lcp); !apierrors.IsServiceUnavailable(err) {
		t.Fatalf("the pass returned %v", err)
	}
	copied := secretOf(cluster, secret.Kubeconfig)
	get(t, copied)
	if !bytes.Equal(copied.Data[secret.KubeconfigDataName], kubeconfig) {
		t.Errorf("the kubeconfig changed to %q", copied.Data[secret.KubeconfigDataName])
	}
	ca := secretOf(cluster, secret.ClusterCA)
	get(t, ca)
	if !bytes.Equal(ca.Data[secret.TLSCrtDataName], issued.cert) {
		t.Errorf("the CA changed to %q", ca.Data[secret.TLSCrtDataName])
	}
}

// trust leaves the credential's Secret as Lodia does once the cluster has these CAs.
func trust(t *testing.T, cluster *clusterv1.Cluster, cas ...ca) string {
	t.Helper()
	var bundle []byte
	for _, ca := range cas {
		bundle = append(bundle, ca.cert...)
	}
	source := credentialSecretOf(cluster)
	get(t, source)
	kubeconfig, err := clientcmd.Load(source.Data[lodiav1alpha1.ValueKey])
	if err != nil {
		t.Fatal(err)
	}
	kubeconfig.Clusters[cluster.Name].CertificateAuthorityData = bundle
	if source.Data[lodiav1alpha1.ValueKey], err = clientcmd.Write(*kubeconfig); err != nil {
		t.Fatal(err)
	}
	source.Data[lodiav1alpha1.CACertKey] = bundle
	if err := k8s.Update(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	return string(bundle)
}

func trustedBy(t *testing.T, cluster *clusterv1.Cluster, purpose secret.Purpose) string {
	t.Helper()
	copied := secretOf(cluster, purpose)
	get(t, copied)
	if purpose == secret.ClusterCA {
		return string(copied.Data[secret.TLSCrtDataName])
	}
	kubeconfig, err := clientcmd.Load(copied.Data[secret.KubeconfigDataName])
	if err != nil {
		t.Fatal(err)
	}
	return string(kubeconfig.Clusters[cluster.Name].CertificateAuthorityData)
}

func copiesTrust(t *testing.T, cluster *clusterv1.Cluster, bundle string) error {
	t.Helper()
	for _, purpose := range []secret.Purpose{secret.Kubeconfig, secret.ClusterCA} {
		if got := trustedBy(t, cluster, purpose); got != bundle {
			return fmt.Errorf("%s has the CAs\n%s\nwant\n%s", secret.Name(cluster.Name, purpose), got, bundle)
		}
	}
	return nil
}

func TestBothCopiesFollowEachWriteOfARotationWithoutAResync(t *testing.T) {
	cluster, _, _, _ := settledCluster(t, "rotated")
	replaced, next := ca{cert: []byte(trustedBy(t, cluster, secret.ClusterCA))}, newCA(t)

	for _, cas := range [][]ca{{replaced, next}, {next}} {
		bundle := trust(t, cluster, cas...)
		eventually(t, func() error { return copiesTrust(t, cluster, bundle) })
	}
}

func TestTheCopiesOfAPausedClusterFollowARotationOnceItIsUnpaused(t *testing.T) {
	cluster, lcp, _, r, replaced := readyControlPlane(t, "rotated-paused")
	pause := func(paused bool) {
		before := cluster.DeepCopy()
		cluster.Spec.Paused = &paused
		if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
	}
	next := newCA(t)

	pause(true)
	var bundle string
	for _, cas := range [][]ca{{replaced, next}, {next}} {
		bundle = trust(t, cluster, cas...)
		passes(t, r, lcp)
		if err := copiesTrust(t, cluster, string(replaced.cert)); err != nil {
			t.Fatalf("while the Cluster was paused: %v", err)
		}
	}
	pause(false)
	passes(t, r, lcp)
	passes(t, r, lcp)
	if err := copiesTrust(t, cluster, bundle); err != nil {
		t.Error(err)
	}
}

func TestACopyThatMissedAWriteOfARotationGetsItInTheNextPass(t *testing.T) {
	killed := errors.New("the process was killed")
	refused := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "a copy", errors.New("a policy denies it"))
	for name, c := range map[string]struct {
		missed, written secret.Purpose
		err             error
	}{
		"killed between the kubeconfig and the CA": {secret.ClusterCA, secret.Kubeconfig, killed},
		"the CA refused":         {secret.ClusterCA, secret.Kubeconfig, refused},
		"the kubeconfig refused": {secret.Kubeconfig, secret.ClusterCA, refused},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, lcp, _, _, replaced := readyControlPlane(t, "rotated-missed")
			misses := false
			r := direct(t, interceptor.Funcs{Apply: func(ctx context.Context, k8s client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				if misses && isSecretApply(obj, secret.Name(cluster.Name, c.missed)) {
					return c.err
				}
				return k8s.Apply(ctx, obj, opts...)
			}})
			passes(t, r, lcp)

			misses = true
			bundle := trust(t, cluster, replaced, newCA(t))
			if err := pass(t.Context(), r, lcp); !errors.Is(err, c.err) {
				t.Fatalf("the pass returned %v", err)
			}
			if got := trustedBy(t, cluster, c.missed); got != string(replaced.cert) {
				t.Fatalf("%s has the CAs\n%s", c.missed, got)
			}
			if got := trustedBy(t, cluster, c.written); got != bundle {
				t.Fatalf("%s has the CAs\n%s\nwant\n%s", c.written, got, bundle)
			}

			misses = false
			if errors.Is(c.err, killed) {
				r = direct(t, interceptor.Funcs{})
			}
			passes(t, r, lcp)
			if err := copiesTrust(t, cluster, bundle); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTheCacheHoldsOnlyWhatAPassReadsOfASecret(t *testing.T) {
	ns := namespace(t)
	mgr := startManager(t, ns)
	kept := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: ns, Name: "kept", Labels: map[string]string{"example.com/team": "ops"},
		Annotations: map[string]string{corev1.LastAppliedConfigAnnotation: `{"data":{"password":"c2VjcmV0"}}`},
	}}
	if err := k8s.Create(t.Context(), kept); err != nil {
		t.Fatal(err)
	}

	cached := &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"}}
	eventually(t, func() error { return mgr.GetCache().Get(t.Context(), client.ObjectKeyFromObject(kept), cached) })
	if len(cached.Labels)+len(cached.Annotations)+len(cached.ManagedFields) != 0 {
		t.Errorf("the cached Secret has the labels %v, the annotations %v and the managed fields %v", cached.Labels, cached.Annotations, cached.ManagedFields)
	}
	var notCached *cache.ErrResourceNotCached
	if err := mgr.GetCache().Get(t.Context(), client.ObjectKeyFromObject(kept), &corev1.Secret{}); !errors.As(err, &notCached) {
		t.Errorf("reading a Secret's data through the cache returned %v", err)
	}
}

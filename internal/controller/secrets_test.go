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

func TestARenewedSourceReachesBothCopiesWithoutAResync(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	cluster, lcp := create(t, ns, "renew")
	cp := controlPlaneOf(cluster)
	eventually(t, func() error { return k8s.Get(t.Context(), client.ObjectKeyFromObject(cp), cp) })
	setReady(t, cp)
	lodiaSecrets(t, cluster, ownedBy(cp))
	eventually(t, func() error {
		get(t, lcp)
		if i := lcp.Status.Initialization.ControlPlaneInitialized; i == nil || !*i {
			return errors.New("not initialized")
		}
		return nil
	})
	settled(t, lcp)

	source := credentialSecretOf(cluster)
	get(t, source)
	source.Data[lodiav1alpha1.ValueKey] = []byte("a renewed kubeconfig")
	source.Data[lodiav1alpha1.CACertKey] = []byte("a renewed CA")
	if err := k8s.Update(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		for purpose, want := range map[secret.Purpose]struct{ key, data string }{
			secret.Kubeconfig: {secret.KubeconfigDataName, "a renewed kubeconfig"},
			secret.ClusterCA:  {secret.TLSCrtDataName, "a renewed CA"},
		} {
			copied := secretOf(cluster, purpose)
			get(t, copied)
			if got := copied.Data[want.key]; string(got) != want.data {
				return fmt.Errorf("%s still holds %.40q", copied.Name, got)
			}
		}
		return nil
	})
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

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

const (
	guardedCRD           = "lodiacontrolplanes.controlplane.lodia.io"
	controlPlanesBinding = "cluster-api-provider-lodia-lodiacontrolplanes"
)

func requireRefused(ctx context.Context, k8s client.Writer, obj client.Object, words string) error {
	err := k8s.Delete(ctx, obj, client.DryRunAll)
	if err == nil {
		return fmt.Errorf("nothing refuses a delete of %T %s", obj, obj.GetName())
	}
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), words) {
		return fmt.Errorf("a delete of %T %s, which the provider's policy has to refuse: %w", obj, obj.GetName(), err)
	}
	return nil
}

func requireTheCRDGuarded(ctx context.Context, k8s client.Writer) error {
	return requireRefused(ctx, k8s, &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: guardedCRD}}, "is deleted only once confirmed")
}

func requireTheControlPlaneGuarded(ctx context.Context, k8s client.Writer, key client.ObjectKey) error {
	return requireRefused(ctx, k8s, &v1alpha1.LodiaControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}, "is deleted only with its Cluster")
}

func deleteAlone(ctx context.Context, k8s client.Client, key client.ObjectKey, interval time.Duration, opts ...client.DeleteOption) error {
	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := k8s.Get(ctx, client.ObjectKey{Name: controlPlanesBinding}, binding); err != nil {
		return err
	}
	if err := k8s.Delete(ctx, binding); err != nil {
		return err
	}
	if err := pollUntil(ctx, interval, func(ctx context.Context) error {
		return k8s.Delete(ctx, &v1alpha1.LodiaControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}, opts...)
	}); err != nil {
		return err
	}
	if err := k8s.Create(ctx, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: binding.Name, Labels: binding.Labels, Annotations: binding.Annotations},
		Spec:       binding.Spec,
	}); err != nil {
		return err
	}
	return pollUntil(ctx, interval, func(ctx context.Context) error { return requireTheControlPlaneGuarded(ctx, k8s, key) })
}

func TestAnObjectIsGuardedWhenItsPolicyRefusesADryRunOfItsDelete(t *testing.T) {
	for name, guard := range map[string]struct {
		words   string
		require func(context.Context, client.Writer) error
	}{
		guardedCRD: {"is deleted only once confirmed", requireTheCRDGuarded},
		scaleKey.Name: {"is deleted only with its Cluster", func(ctx context.Context, k8s client.Writer) error {
			return requireTheControlPlaneGuarded(ctx, k8s, scaleKey)
		}},
	} {
		resource := schema.GroupResource{Resource: "guarded"}
		for _, c := range []struct {
			name    string
			answer  error
			failure string
		}{
			{"the policy's refusal", apierrors.NewForbidden(resource, name, errors.New(name+" "+guard.words)), ""},
			{"a refusal of something else", apierrors.NewForbidden(resource, name, errors.New("another reason")), "which the provider's policy has to refuse"},
			{"no refusal", nil, "nothing refuses a delete"},
			{"no such object", apierrors.NewNotFound(resource, name), "not found"},
		} {
			t.Run(name+": "+c.name, func(t *testing.T) {
				k8s := interceptor.NewClient(fake.NewClientBuilder().WithScheme(clientScheme).Build(), interceptor.Funcs{
					Delete: func(_ context.Context, _ client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						options := (&client.DeleteOptions{}).ApplyOptions(opts)
						if obj.GetName() != name || !slices.Equal(options.DryRun, []string{metav1.DryRunAll}) {
							t.Errorf("a delete of %s with the dry run %v", obj.GetName(), options.DryRun)
						}
						return c.answer
					},
				})
				requireFailure(t, guard.require(t.Context(), k8s), c.failure)
			})
		}
	}
}

func TestALodiaControlPlaneIsDeletedAloneOnceThePolicyLetsGoAndThePolicyRefusesAgain(t *testing.T) {
	const late = 2
	lcp, _ := deletedAlone()
	lcp.DeletionTimestamp = nil
	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: controlPlanesBinding, Labels: map[string]string{"a": "label"}},
		Spec:       admissionregistrationv1.ValidatingAdmissionPolicyBindingSpec{PolicyName: controlPlanesBinding},
	}
	refuses, behind := true, 0
	var sent []metav1.DeletionPropagation
	k8s := interceptor.NewClient(managementOf(lcp, binding), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*v1alpha1.LodiaControlPlane); !ok {
				return c.Delete(ctx, obj, opts...)
			}
			bound := c.Get(ctx, client.ObjectKeyFromObject(binding), &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}) == nil
			if behind++; behind > late {
				refuses, behind = bound, 0
			}
			if refuses {
				return apierrors.NewForbidden(schema.GroupResource{}, obj.GetName(), errors.New("LodiaControlPlane "+obj.GetName()+" is deleted only with its Cluster"))
			}
			if options := (&client.DeleteOptions{}).ApplyOptions(opts); len(options.DryRun) == 0 {
				sent = append(sent, ptr.Deref(options.PropagationPolicy, ""))
			}
			return c.Delete(ctx, obj, opts...)
		},
	})
	bounded, cancel := within(t.Context(), 5*time.Second)
	defer cancel()
	requireNoError(t, deleteAlone(bounded, k8s, scaleKey, time.Millisecond, client.PropagationPolicy(metav1.DeletePropagationForeground)))

	if !refuses {
		t.Error("returned before the policy refused again")
	}
	requireNoError(t, k8s.Get(t.Context(), scaleKey, lcp))
	if lcp.DeletionTimestamp.IsZero() || !slices.Equal(sent, []metav1.DeletionPropagation{metav1.DeletePropagationForeground}) {
		t.Errorf("the LodiaControlPlane was deleted at %v by deletes of the propagations %v, want one of Foreground", lcp.DeletionTimestamp, sent)
	}
	again := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	requireNoError(t, k8s.Get(t.Context(), client.ObjectKeyFromObject(binding), again))
	if !maps.Equal(again.Labels, binding.Labels) || again.Spec.PolicyName != binding.Spec.PolicyName {
		t.Errorf("the binding came back with the labels %v for policy %s", again.Labels, again.Spec.PolicyName)
	}
}

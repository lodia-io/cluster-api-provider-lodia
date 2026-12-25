// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const guardedCRD = "lodiacontrolplanes.controlplane.lodia.io"

func requireTheCRDGuarded(ctx context.Context, k8s client.Writer) error {
	err := k8s.Delete(ctx, &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: guardedCRD}}, client.DryRunAll)
	if err == nil {
		return fmt.Errorf("nothing refuses a delete of CustomResourceDefinition %s", guardedCRD)
	}
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "is deleted only once confirmed") {
		return fmt.Errorf("a delete of CustomResourceDefinition %s, which the provider's policy has to refuse: %w", guardedCRD, err)
	}
	return nil
}

func TestTheCRDIsGuardedWhenThePolicyRefusesADryRunOfItsDelete(t *testing.T) {
	resource := schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}
	cases := []struct {
		name    string
		answer  error
		failure string
	}{
		{"the policy's refusal", apierrors.NewForbidden(resource, guardedCRD, errors.New("CustomResourceDefinition "+guardedCRD+" is deleted only once confirmed")), ""},
		{"a refusal of something else", apierrors.NewForbidden(resource, guardedCRD, errors.New("another reason")), "which the provider's policy has to refuse"},
		{"no refusal", nil, "nothing refuses a delete"},
		{"no CRD", apierrors.NewNotFound(resource, guardedCRD), "not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k8s := interceptor.NewClient(fake.NewClientBuilder().WithScheme(clientScheme).Build(), interceptor.Funcs{
				Delete: func(_ context.Context, _ client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					options := (&client.DeleteOptions{}).ApplyOptions(opts)
					if obj.GetName() != guardedCRD || !slices.Equal(options.DryRun, []string{metav1.DryRunAll}) {
						t.Errorf("a delete of %s with the dry run %v", obj.GetName(), options.DryRun)
					}
					return c.answer
				},
			})
			requireFailure(t, requireTheCRDGuarded(t.Context(), k8s), c.failure)
		})
	}
}

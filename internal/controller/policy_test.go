// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	ownCRD      = "lodiacontrolplanes.controlplane.lodia.io"
	templateCRD = "lodiacontrolplanetemplates.controlplane.lodia.io"
)

func crdNamed(name string) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apiextensions.k8s.io/v1", Kind: "CustomResourceDefinition"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}
}

func TestNoGitOpsToolPrunesTheCRDByItself(t *testing.T) {
	crd := crdNamed(ownCRD)
	get(t, crd)
	for annotation, want := range map[string]string{
		"argocd.argoproj.io/sync-options":   "Prune=confirm",
		"kustomize.toolkit.fluxcd.io/prune": "disabled",
	} {
		if got := crd.Annotations[annotation]; got != want {
			t.Errorf("the annotation %s is %q, want %q", annotation, got, want)
		}
	}
}

func TestTheCRDIsDeletedOnlyOnceConfirmed(t *testing.T) {
	const message = "CustomResourceDefinition " + ownCRD + " is deleted only once confirmed, and deleting it takes every LodiaControlPlane with it: " +
		"kubectl annotate customresourcedefinition " + ownCRD + " --overwrite " + lodiav1alpha1.DeletionConfirmedAnnotation + "=true"
	annotate := func(t *testing.T, value string) {
		t.Helper()
		patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%s}}}`, lodiav1alpha1.DeletionConfirmedAnnotation, value)
		if err := k8s.Patch(context.Background(), crdNamed(ownCRD), client.RawPatch(types.MergePatchType, patch)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { annotate(t, `null`) })

	for way, remove := range map[string]func(string) error{
		"a delete": func(name string) error { return k8s.Delete(t.Context(), crdNamed(name), client.DryRunAll) },
		"a delete of a collection": func(name string) error {
			return k8s.DeleteAllOf(t.Context(), crdNamed(name), client.DryRunAll, client.MatchingFields{"metadata.name": name})
		},
	} {
		for name, value := range map[string]string{
			"no annotation":  `null`,
			"an empty value": `""`,
			"false":          `"false"`,
			"True":           `"True"`,
		} {
			t.Run(way+" with "+name, func(t *testing.T) {
				annotate(t, value)
				if err := remove(ownCRD); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), message) {
					t.Errorf("want Forbidden with %q, got %v", message, err)
				}
				if err := remove(templateCRD); err != nil {
					t.Errorf("want the delete of %s let through, got %v", templateCRD, err)
				}
			})
		}
		t.Run(way+" once confirmed", func(t *testing.T) {
			annotate(t, `"true"`)
			if err := remove(ownCRD); err != nil {
				t.Errorf("want the delete let through, got %v", err)
			}
		})
	}
}

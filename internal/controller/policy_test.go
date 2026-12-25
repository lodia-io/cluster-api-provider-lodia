// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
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

func guarded(t *testing.T, lcp *v1alpha1.LodiaControlPlane, refusal string, change func(*admissionregistrationv1.ValidatingAdmissionPolicy)) *admissionregistrationv1.ValidatingAdmissionPolicy {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "policies", "lodiacontrolplanes.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	policy, binding := &admissionregistrationv1.ValidatingAdmissionPolicy{}, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	docs := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), len(raw))
	if err := errors.Join(docs.Decode(policy), docs.Decode(binding)); err != nil {
		t.Fatal(err)
	}
	change(policy)
	until := func(ctx context.Context, what string, reached func(error) bool) {
		t.Helper()
		var last error
		if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, time.Minute, true, func(ctx context.Context) (bool, error) {
			last = k8s.Delete(ctx, lcp, client.DryRunAll)
			return reached(last), nil
		}); err != nil {
			t.Fatalf("want the delete %s, got %v: %v", what, last, err)
		}
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, obj := range []client.Object{binding, policy} {
			if err := client.IgnoreNotFound(k8s.Delete(ctx, obj)); err != nil {
				t.Error(err)
			}
		}
		until(ctx, "let through once the policy is gone", func(err error) bool { return err == nil })
	})
	for _, obj := range []client.Object{policy, binding} {
		if err := k8s.Create(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	until(t.Context(), fmt.Sprintf("refused with %q", refusal), func(err error) bool { return err != nil && strings.Contains(err.Error(), refusal) })
	return policy
}

func TestALodiaControlPlaneIsDeletedOnlyWithItsCluster(t *testing.T) {
	const message = "LodiaControlPlane demo-cp is deleted only with its Cluster: to end the cluster, delete Cluster demo"
	naming := func(group, kind, name string) func(*testing.T, *clusterv1.Cluster) {
		return func(t *testing.T, cluster *clusterv1.Cluster) {
			t.Helper()
			before := cluster.DeepCopy()
			cluster.Spec.ControlPlaneRef = clusterv1.ContractVersionedObjectReference{APIGroup: group, Kind: kind, Name: name}
			if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}
		}
	}
	beside := func(t *testing.T, cluster *clusterv1.Cluster) {
		t.Helper()
		another := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: "another"}, Spec: *cluster.Spec.DeepCopy()}
		another.Spec.ControlPlaneRef.Name = "another-cp"
		if err := k8s.Create(t.Context(), another); err != nil {
			t.Fatal(err)
		}
	}
	carrying := func(uid func(*v1alpha1.LodiaControlPlane) string) func(*testing.T, *clusterv1.Cluster) {
		return func(t *testing.T, cluster *clusterv1.Cluster) {
			t.Helper()
			updateSpec(t, lodiaControlPlaneIn(t, cluster.Namespace), func(l *v1alpha1.LodiaControlPlane) {
				metav1.SetMetaDataAnnotation(&l.ObjectMeta, v1alpha1.UIDAnnotation, uid(l))
			})
		}
	}
	rows := []struct {
		name    string
		refused bool
		change  func(*testing.T, *clusterv1.Cluster)
	}{
		{"its Cluster lives", true, func(*testing.T, *clusterv1.Cluster) {}},
		{"its Cluster is paused", true, func(t *testing.T, cluster *clusterv1.Cluster) { setPaused(t, cluster, true) }},
		{"its Cluster lives, and another beside it", true, beside},
		{"its Cluster lives, and it carries its own UID", true, carrying(func(l *v1alpha1.LodiaControlPlane) string { return string(l.UID) })},
		{"it is a copy, which carries the UID of another", false, carrying(func(*v1alpha1.LodiaControlPlane) string { return sourceUID })},
		{"its Cluster is being deleted", false, startDeletingTheCluster},
		{"its Cluster is being deleted, and another lives beside it", false, func(t *testing.T, cluster *clusterv1.Cluster) {
			beside(t, cluster)
			startDeletingTheCluster(t, cluster)
		}},
		{"its Cluster is gone, and one of the same name lives in another namespace", false, deleteTheCluster},
		{"its Cluster names another LodiaControlPlane", false, naming(v1alpha1.GroupVersion.Group, "LodiaControlPlane", "another-cp")},
		{"its Cluster names another kind", false, naming(v1alpha1.GroupVersion.Group, "LodiaControlPlaneTemplate", "demo-cp")},
		{"its Cluster names the same kind of another group", false, naming("example.com", "LodiaControlPlane", "demo-cp")},
		{"its Cluster names no control plane", false, naming("", "", "")},
		{"its namespace is being deleted", false, func(t *testing.T, cluster *clusterv1.Cluster) {
			if err := k8s.Delete(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: cluster.Namespace}}); err != nil {
				t.Fatal(err)
			}
		}},
	}
	var lcps []*v1alpha1.LodiaControlPlane
	for _, row := range rows {
		cluster, lcp := create(t, namespace(t), "demo")
		row.change(t, cluster)
		lcps = append(lcps, lcp)
	}

	for as, change := range map[string]func(*admissionregistrationv1.ValidatingAdmissionPolicy){
		"as shipped": func(*admissionregistrationv1.ValidatingAdmissionPolicy) {},
		"with Fail, so that an error shows": func(policy *admissionregistrationv1.ValidatingAdmissionPolicy) {
			policy.Spec.FailurePolicy = new(admissionregistrationv1.Fail)
		},
	} {
		t.Run(as, func(t *testing.T) {
			guarded(t, lcps[0], message, change)
			for i, row := range rows {
				for way, remove := range map[string]func() error{
					"a delete": func() error { return k8s.Delete(t.Context(), lcps[i], client.DryRunAll) },
					"a delete of the collection": func() error {
						return k8s.DeleteAllOf(t.Context(), &v1alpha1.LodiaControlPlane{}, client.InNamespace(lcps[i].Namespace), client.DryRunAll)
					},
				} {
					t.Run(way+" while "+row.name, func(t *testing.T) {
						eventually(t, func() error {
							err := remove()
							switch {
							case !row.refused && err != nil:
								return fmt.Errorf("want the delete let through, got %w", err)
							case row.refused && err == nil:
								return errors.New("nothing refuses the delete")
							case row.refused && (!apierrors.IsForbidden(err) || !strings.HasSuffix(err.Error(), message)):
								return fmt.Errorf("want Forbidden with %q, got %w", message, err)
							}
							return nil
						})
					})
				}
			}
		})
	}
}

func TestALodiaControlPlaneIsLetGoWhereTheAPIServerCannotReadTheClusters(t *testing.T) {
	const notServed = "cluster.x-k8s.io/v1beta3"
	_, lcp := create(t, namespace(t), "demo")
	var shipped *admissionregistrationv1.FailurePolicyType
	policy := guarded(t, lcp, notServed, func(policy *admissionregistrationv1.ValidatingAdmissionPolicy) {
		policy.Spec.ParamKind.APIVersion = notServed
		shipped, policy.Spec.FailurePolicy = policy.Spec.FailurePolicy, new(admissionregistrationv1.Fail)
	})
	policy.Spec.FailurePolicy = shipped
	if err := k8s.Update(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error { return k8s.Delete(t.Context(), lcp, client.DryRunAll) })
}

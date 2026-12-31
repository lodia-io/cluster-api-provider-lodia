// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

var capdKinds = []string{"DevCluster", "DevMachineTemplate"}

var shownManifests = regexp.MustCompile("(?ms)^```yaml\n(apiVersion: .*?\n)```$")

func moduleDir(t *testing.T, module string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", module).Output()
	if err != nil {
		t.Fatalf("find %s: %v", module, err)
	}
	return strings.TrimSpace(string(out))
}

func TestEveryObjectOfTheTestdataAndOfTheDocsIsAcceptedByTheCRDOfItsKind(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set; run make test")
	}
	capi := moduleDir(t, "sigs.k8s.io/cluster-api")
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join(capi, "core", "config", "crd", "bases"),
			filepath.Join(capi, "bootstrap", "kubeadm", "config", "crd", "bases"),
			filepath.Join(moduleDir(t, "go.lodia.io/lodia/api"), "crds"),
			filepath.Join("..", "..", "api", "crds"),
		},
		ErrorIfCRDPathMissing: true,
		UseExistingCluster:    new(false),
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	k8s, err := client.NewWithWatch(cfg, client.Options{Scheme: controller.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	capd := map[string]*unstructured.Unstructured{}
	dryRun := interceptor.NewClient(k8s, interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*corev1.Namespace); ok {
			return client.IgnoreAlreadyExists(c.Create(ctx, obj, opts...))
		}
		if kind := obj.GetObjectKind().GroupVersionKind().Kind; slices.Contains(capdKinds, kind) {
			capd[kind] = obj.(*unstructured.Unstructured)
			return nil
		}
		return c.Create(ctx, obj, append(opts, client.DryRunAll)...)
	}})
	for _, file := range renderedFiles(t) {
		for _, version := range []string{previousKubernetes, newestKubernetes} {
			t.Run(file+" at "+version, func(t *testing.T) {
				manifest, err := render(file, testdataVariables(scaleKey.Name, version))
				if err != nil {
					t.Fatal(err)
				}
				if err := createAll(t.Context(), dryRun, manifest); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	if got := slices.Sorted(maps.Keys(capd)); !slices.Equal(got, capdKinds) {
		t.Errorf("the kinds left out are %v, want CAPD's %v", got, capdKinds)
	}
	for page, blocks := range map[string]int{"README.md": 1, "docs/create.md": 3, "docs/cluster-class.md": 1, "docs/try-on-kind.md": 1, rotationPage: 1} {
		t.Run(page, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", page))
			if err != nil {
				t.Fatal(err)
			}
			shown := shownManifests.FindAllSubmatch(raw, -1)
			if len(shown) != blocks {
				t.Fatalf("%s shows %d manifests in blocks of yaml that start a line, want %d", page, len(shown), blocks)
			}
			for _, block := range shown {
				for manifest := range strings.SplitSeq(string(block[1]), "\n---\n") {
					obj := &unstructured.Unstructured{}
					if err := yaml.Unmarshal([]byte(manifest), &obj.Object); err != nil {
						t.Fatal(err)
					}
					if run, ok := capd[obj.GetKind()]; ok {
						sameKeys := maps.EqualFunc(obj.GetAnnotations(), run.GetAnnotations(), func(string, string) bool { return true })
						if obj.GetAPIVersion() != run.GetAPIVersion() || !sameKeys || !reflect.DeepEqual(obj.Object["spec"], run.Object["spec"]) {
							t.Errorf("%s %s is %v, want the version, the annotations and the spec of the one that the e2e runs: %v", obj.GetKind(), obj.GetName(), obj.Object, run.Object)
						}
						continue
					}
					namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: obj.GetNamespace()}}
					if err := client.IgnoreAlreadyExists(k8s.Create(t.Context(), namespace)); err != nil {
						t.Fatal(err)
					}
					if err := k8s.Create(t.Context(), obj, client.DryRunAll, client.FieldValidation("Strict")); err != nil {
						t.Errorf("%s %s: %v", obj.GetKind(), obj.GetName(), err)
					}
				}
			}
		})
	}
	t.Run("the edit that replaces the workers is refused before the rotation is over", func(t *testing.T) {
		manifest, err := render("workers.yaml", testdataVariables(scaleKey.Name, newestKubernetes))
		if err != nil {
			t.Fatal(err)
		}
		workers := &unstructured.Unstructured{}
		for document := range strings.SplitSeq(string(manifest), "\n---\n") {
			if strings.Contains(document, "kind: MachineDeployment\n") {
				if err := yaml.Unmarshal([]byte(document), &workers.Object); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := k8s.Create(t.Context(), workers); err != nil {
			t.Fatal(err)
		}
		edit := func(end string) error {
			return k8s.Patch(t.Context(), workers.DeepCopy(), client.RawPatch(types.MergePatchType, replacing(t, scaleKey, end)))
		}
		if err := edit(""); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "spec.rollout.after") {
			t.Errorf("without an end the edit returned %v", err)
		}
		if err := edit("2026-12-31T12:00:00Z"); err != nil {
			t.Error(err)
		}
	})
}

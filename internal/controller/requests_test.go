// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type requests struct {
	mu   sync.Mutex
	seen []string
}

func (q *requests) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("watch") != "true" {
			q.mu.Lock()
			q.seen = append(q.seen, r.Method+" "+r.URL.Path)
			q.mu.Unlock()
		}
		return next.RoundTrip(r)
	})
}

func (q *requests) reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seen = nil
}

func (q *requests) all() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.seen)
}

func (q *requests) writesTo(paths ...string) []string {
	var out []string
	for _, r := range q.all() {
		method, path, _ := strings.Cut(r, " ")
		if method != http.MethodGet && slices.Contains(paths, path) {
			out = append(out, r)
		}
	}
	return out
}

func statusPathOf(lcp *v1alpha1.LodiaControlPlane) string {
	return fmt.Sprintf("/apis/%s/namespaces/%s/lodiacontrolplanes/%s/status", v1alpha1.GroupVersion, lcp.Namespace, lcp.Name)
}

type stored struct {
	kind     schema.GroupVersionKind
	resource string
	name     string
}

func (s stored) object(namespace string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(s.kind)
	u.SetNamespace(namespace)
	u.SetName(s.name)
	return u
}

func (s stored) path(namespace string) string {
	prefix := "/apis/" + s.kind.GroupVersion().String()
	if s.kind.Group == "" {
		prefix = "/api/" + s.kind.Version
	}
	return fmt.Sprintf("%s/namespaces/%s/%s/%s", prefix, namespace, s.resource, s.name)
}

func providersFields(u *unstructured.Unstructured) map[string]any {
	return map[string]any{
		"spec": u.Object["spec"], "type": u.Object["type"], "data": u.Object["data"],
		"labels": u.GetLabels(), "owners": u.GetOwnerReferences(),
	}
}

func settledCluster(t *testing.T, name string) (*clusterv1.Cluster, *v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane, *requests) {
	t.Helper()
	ns := namespace(t)
	sent := &requests{}
	cfg := rest.CopyConfig(asController)
	cfg.Wrap(sent.wrap)
	startManagerOn(t, cfg, controller.Config{Namespace: ns, Concurrency: 10})
	cluster, lcp := create(t, ns, name)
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
	sent.reset()
	return cluster, lcp, cp, sent
}

func unreportedStatusWrites(t *testing.T, cp *lodiav1alpha1.ControlPlane, n int) {
	t.Helper()
	for i := range n {
		get(t, cp)
		meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
			Type: lodiav1alpha1.ConditionAccessReady, Status: metav1.ConditionTrue, Reason: "Probing",
			Message: fmt.Sprintf("write %d", i), ObservedGeneration: cp.Generation,
		})
		if err := k8s.Status().Update(t.Context(), cp); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPassWithNothingToChangeSendsNoRequest(t *testing.T) {
	cluster, lcp, cp, sent := settledCluster(t, "quiet")

	unreportedStatusWrites(t, cp, 30)

	credential := credentialOf(cluster)
	get(t, credential)
	credential.Status.Conditions = []metav1.Condition{{
		Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonIssued,
		Message: "the token works", LastTransitionTime: metav1.Now(),
	}}
	if err := k8s.Status().Update(t.Context(), credential); err != nil {
		t.Fatal(err)
	}

	copied := secretOf(cluster, secret.Kubeconfig)
	get(t, copied)
	copied.Labels["example.com/team"] = "ops"
	if err := k8s.Update(t.Context(), copied); err != nil {
		t.Fatal(err)
	}

	get(t, cp)
	before := cp.DeepCopy()
	metav1.SetMetaDataAnnotation(&cp.ObjectMeta, lodiav1alpha1.KeepSnapshotsAnnotation, "true")
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before), client.FieldOwner("person")); err != nil {
		t.Fatal(err)
	}
	settled(t, lcp)

	before = cp.DeepCopy()
	cp.Spec.Paused = new(true)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before), client.FieldOwner("operator")); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		get(t, lcp)
		return ready(lcp, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "generation 1 of 2")
	})
	settled(t, lcp)

	if got, want := sent.all(), []string{"PATCH " + statusPathOf(lcp)}; !slices.Equal(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestADeletionThatWaitsForLodiaSendsARequestOnlyForANewMessage(t *testing.T) {
	cluster, lcp, cp, sent := settledCluster(t, "waiting")
	before := cp.DeepCopy()
	cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	startDeletingTheCluster(t, cluster)
	if err := k8s.Delete(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
	says := func(message string) {
		t.Helper()
		eventually(t, func() error {
			get(t, lcp)
			return deletingIs(lcp, v1alpha1.WaitingForControlPlaneDeletionReason, message)
		})
		settled(t, lcp)
	}
	says("waiting for ControlPlane " + cp.Namespace + "/" + cp.Name + " to be deleted")

	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonDeleting, "DatastoreReady: deleting the snapshots")
	says("DatastoreReady: deleting the snapshots")
	sent.reset()

	unreportedStatusWrites(t, cp, 10)
	settled(t, lcp)
	if got := sent.all(); len(got) != 0 {
		t.Errorf("sent %v for status writes that change nothing the provider reports", got)
	}

	lodiaSaysReady(t, cp, cp.Generation, lodiav1alpha1.ReasonDeleting, "DatastoreReady: the store refused the delete")
	says("DatastoreReady: the store refused the delete")
	if got, want := sent.all(), []string{"PATCH " + statusPathOf(lcp)}; !slices.Equal(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestWhatTheProviderWroteIsPutRightByOneApplyOfThatObject(t *testing.T) {
	cluster, _, _, sent := settledCluster(t, "put-right")
	ns := cluster.Namespace
	secretKind := corev1.SchemeGroupVersion.WithKind("Secret")
	controlPlane := stored{lodiav1alpha1.GroupVersion.WithKind("ControlPlane"), "controlplanes", cluster.Name}
	credential := stored{lodiav1alpha1.GroupVersion.WithKind("ComponentCredential"), "componentcredentials", credentialOf(cluster).Name}
	kubeconfig := stored{secretKind, "secrets", secretOf(cluster, secret.Kubeconfig).Name}
	clusterCA := stored{secretKind, "secrets", secretOf(cluster, secret.ClusterCA).Name}
	paths := []string{controlPlane.path(ns), credential.path(ns), kubeconfig.path(ns), clusterCA.path(ns)}

	withoutLabels := func(u *unstructured.Unstructured) { u.SetLabels(nil) }
	withData := func(key string) func(*unstructured.Unstructured) {
		return func(u *unstructured.Unstructured) { u.Object["data"] = map[string]any{key: "ZWRpdGVk"} }
	}
	for _, row := range []struct {
		name   string
		object stored
		change func(*unstructured.Unstructured)
	}{
		{"a field of the ControlPlane's spec", controlPlane, func(u *unstructured.Unstructured) {
			u.Object["spec"].(map[string]any)["version"] = "v1.35.9"
		}},
		{"the Cluster's label of the ControlPlane", controlPlane, withoutLabels},
		{"blockOwnerDeletion of the ControlPlane's owner reference", controlPlane, func(u *unstructured.Unstructured) {
			owners := u.GetOwnerReferences()
			owners[0].BlockOwnerDeletion = new(false)
			u.SetOwnerReferences(owners)
		}},
		{"the access of the credential", credential, func(u *unstructured.Unstructured) {
			delete(u.Object["spec"].(map[string]any), "access")
		}},
		{"the credential", credential, nil},
		{"the data of the kubeconfig copy", kubeconfig, withData(secret.KubeconfigDataName)},
		{"the label of the kubeconfig copy", kubeconfig, withoutLabels},
		{"the managed fields of the kubeconfig copy", kubeconfig, func(u *unstructured.Unstructured) {
			u.SetManagedFields([]metav1.ManagedFieldsEntry{{}})
		}},
		{"the kubeconfig copy", kubeconfig, nil},
		{"the data of the CA copy", clusterCA, withData(secret.TLSCrtDataName)},
		{"the label of the CA copy", clusterCA, withoutLabels},
		{"the CA copy", clusterCA, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			u := row.object.object(ns)
			get(t, u)
			want := providersFields(u)
			sent.reset()
			if row.change == nil {
				if err := k8s.Delete(t.Context(), u); err != nil {
					t.Fatal(err)
				}
			} else {
				changed := u.DeepCopy()
				row.change(changed)
				if err := k8s.Update(t.Context(), changed); err != nil {
					t.Fatal(err)
				}
			}

			check := func() error {
				put := row.object.object(ns)
				if err := k8s.Get(t.Context(), client.ObjectKeyFromObject(put), put); err != nil {
					return err
				}
				if diff := cmp.Diff(want, providersFields(put)); diff != "" {
					return fmt.Errorf("not put right (-want +got):\n%s", diff)
				}
				if got, want := sent.writesTo(paths...), []string{"PATCH " + row.object.path(ns)}; !slices.Equal(got, want) {
					return fmt.Errorf("writes %v, want %v", got, want)
				}
				return nil
			}
			eventually(t, check)
			consistently(t, check)
		})
	}
}

type lagging struct {
	shown          func(*unstructured.Unstructured, client.ObjectKey) error
	applies, reads int
}

func lagBehind(t *testing.T, r *controller.Reconciler) *lagging {
	t.Helper()
	l := &lagging{}
	r.Client = direct(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if isControlPlane(obj) && l.shown != nil {
				return l.shown(obj.(*unstructured.Unstructured), key)
			}
			return c.Get(ctx, key, obj, opts...)
		},
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if isControlPlaneApply(obj) {
				l.applies++
			}
			return c.Apply(ctx, obj, opts...)
		},
	}).Client
	r.APIReader = direct(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if isControlPlane(obj) {
				l.reads++
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).APIReader
	return l
}

// The API server's record of an apply has whole seconds.
// Two applies within one second leave the same record, and a pass could not tell them apart.
func aSecondGoesBy() { time.Sleep(time.Second) }

func TestACacheThatLagsBehindCostsAReadAndNoWrite(t *testing.T) {
	t.Run("it has no ControlPlane yet", func(t *testing.T) {
		_, lcp, _, r, _ := readyControlPlane(t, "lag-none")
		lag := lagBehind(t, r)
		lag.shown = func(_ *unstructured.Unstructured, key client.ObjectKey) error {
			return apierrors.NewNotFound(schema.GroupResource{Group: lodiav1alpha1.GroupVersion.Group, Resource: "controlplanes"}, key.Name)
		}

		passes(t, r, lcp)
		if lag.applies != 0 || lag.reads != 1 {
			t.Errorf("%d applies and %d reads, want none and one", lag.applies, lag.reads)
		}
	})

	t.Run("it has the ControlPlane of before the last apply", func(t *testing.T) {
		cluster, lcp, _, r, _ := readyControlPlane(t, "lag-old")
		lag := lagBehind(t, r)
		old := stored{lodiav1alpha1.GroupVersion.WithKind("ControlPlane"), "controlplanes", cluster.Name}.object(cluster.Namespace)
		get(t, old)
		aSecondGoesBy()
		updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
		passes(t, r, lcp)
		lag.applies, lag.reads = 0, 0
		lag.shown = func(u *unstructured.Unstructured, _ client.ObjectKey) error {
			old.DeepCopyInto(u)
			return nil
		}

		passes(t, r, lcp)
		if lag.applies != 0 || lag.reads != 1 {
			t.Errorf("%d applies and %d reads, want none and one", lag.applies, lag.reads)
		}
		get(t, lcp)
		if err := ready(lcp, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "generation 1 of 2"); err != nil {
			t.Error(err)
		}
	})
}

func TestAnApplyOfTheProvidersOwnThatLandsLateIsPutRight(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "lands-late")
	var first []byte
	r := direct(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if first == nil && isControlPlaneApply(obj) {
				var err error
				if first, err = json.Marshal(obj); err != nil {
					return err
				}
			}
			return c.Apply(ctx, obj, opts...)
		},
	})
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	passes(t, r, lcp)
	aSecondGoesBy()

	cp := controlPlaneOf(cluster)
	if err := k8s.Patch(t.Context(), cp, client.RawPatch(types.ApplyYAMLPatchType, first), client.FieldOwner(controller.FieldManager), client.ForceOwnership); err != nil {
		t.Fatal(err)
	}
	get(t, cp)
	if cp.Spec.Version != "v1.35.8" {
		t.Fatalf("version %s: the late apply left no trace, and the test proves nothing", cp.Spec.Version)
	}

	passes(t, r, lcp)
	get(t, cp)
	if cp.Spec.Version != "v1.35.9" {
		t.Errorf("version %s, want the one of the last input", cp.Spec.Version)
	}
}

func TestAControlPlaneThatOnlyTheCacheStillHasIsMadeAnew(t *testing.T) {
	cluster, lcp, cp, r := createdControlPlane(t, "only-cached")
	lag := lagBehind(t, r)
	old := stored{lodiav1alpha1.GroupVersion.WithKind("ControlPlane"), "controlplanes", cluster.Name}.object(cluster.Namespace)
	get(t, old)
	if err := confirmedDelete(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	lag.shown = func(u *unstructured.Unstructured, _ client.ObjectKey) error {
		old.DeepCopyInto(u)
		return nil
	}

	passes(t, r, lcp)
	made := controlPlaneOf(cluster)
	get(t, made)
	if made.UID == cp.UID || made.Spec.Version != "v1.35.9" {
		t.Errorf("ControlPlane %s at %s, want a new one at v1.35.9 and not %s", made.UID, made.Spec.Version, cp.UID)
	}
}

func TestAPredecessorsSourceIsNotTakenForOneAlreadyCopied(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "successor")
	r := direct(t, interceptor.Funcs{})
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
	reads := 0
	r.APIReader = direct(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == credentialSecretOf(cluster).Name {
				reads++
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).APIReader

	passes(t, r, lcp)
	get(t, lcp)
	if i := lcp.Status.Initialization.ControlPlaneInitialized; i != nil {
		t.Errorf("initialized from the Secrets of a predecessor: %+v", lcp.Status)
	}
	if reads == 0 {
		t.Error("the source was not read past the cache")
	}
}

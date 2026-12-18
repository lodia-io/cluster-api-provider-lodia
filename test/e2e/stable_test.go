// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"go.lodia.io/cluster-api-provider-lodia/internal/controller"
)

// Cluster API waits until four reads 15 seconds apart agree, and then holds them with a read every 5 seconds:
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/test/framework/resourceversion_helpers.go#L44-L76
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/test/e2e/config/docker.yaml#L272-L273
const (
	settleInterval = 15 * time.Second
	settleReads    = 4
	holdInterval   = 5 * time.Second
	holdWindow     = 2 * time.Minute
)

type stamp struct{ what, value string }

type snapshot map[string]stamp

// Lodia and etcd-druid write by themselves, so the resourceVersion of what is theirs says nothing of the provider.
// etcd-druid writes the Etcd's status every 15 seconds.
// So the ControlPlane and the ComponentCredential are stamped by the provider's own entry of managedFields, which only an apply that changes something moves.
// What the ControlPlane controls is stamped by its UID: PKI adds a time to <cp>-client-ca some minutes after the cluster is up:
// https://github.com/gardener/etcd-druid/blob/v0.39.0/internal/controller/etcd/reconciler.go#L147
// https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/internal/controller/datastore/etcd.go#L452-L462
// https://github.com/lodia-io/lodia/blob/323b9bfd7f24f051b3fd284b9cbc62962e5ff967/internal/controller/pki/trust.go#L52-L79
func snapshotOf(ctx context.Context, c client.Reader, namespace string) (snapshot, error) {
	graph, err := listGraph(ctx, c, namespace)
	if err != nil {
		return nil, err
	}
	stamps := snapshot{}
	for _, obj := range graph {
		switch obj.GroupVersionKind() {
		case etcdKind:
		case controlPlaneKind, credentialKind:
			var entries []string
			for _, entry := range obj.GetManagedFields() {
				if entry.Manager != controller.FieldManager {
					continue
				}
				raw, err := json.Marshal(entry)
				if err != nil {
					return nil, err
				}
				entries = append(entries, string(raw))
			}
			if len(entries) == 0 {
				return nil, fmt.Errorf("%s has no entry of %s in managedFields: nothing shows a loop of the provider's", describe(obj), controller.FieldManager)
			}
			slices.Sort(entries)
			stamps[describe(obj)] = stamp{"managedFields entry of " + controller.FieldManager, strings.Join(entries, "\n")}
		default:
			if owner := metav1.GetControllerOf(obj); owner != nil && owner.APIVersion == controlPlaneKind.GroupVersion().String() && owner.Kind == controlPlaneKind.Kind {
				stamps[describe(obj)] = stamp{"UID", string(obj.GetUID())}
				continue
			}
			stamps[describe(obj)] = stamp{"resourceVersion", obj.GetResourceVersion()}
		}
	}
	return stamps, nil
}

func (s snapshot) changesTo(next snapshot) []string {
	var changes []string
	for _, name := range slices.Sorted(maps.Keys(s)) {
		switch was, now := s[name], next[name]; {
		case now == stamp{}:
			changes = append(changes, name+" is gone")
		case now != was && now.what == "resourceVersion":
			changes = append(changes, fmt.Sprintf("%s: the resourceVersion went from %s to %s", name, was.value, now.value))
		case now != was:
			changes = append(changes, fmt.Sprintf("%s: the %s changed", name, now.what))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(next)) {
		if _, ok := s[name]; !ok {
			changes = append(changes, name+" is new")
		}
	}
	return changes
}

// A request that the end of a context cuts short reports only context.DeadlineExceeded, so the cause names the bound.
func within(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, d, fmt.Errorf("%w after %s", context.DeadlineExceeded, d))
}

func endedBy(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil && wait.Interrupted(err) {
		return cause
	}
	return err
}

func settle(ctx context.Context, c client.Reader, namespace string, bound, interval time.Duration) (snapshot, error) {
	bounded, cancel := within(ctx, bound)
	defer cancel()
	var previous snapshot
	var agreed int
	var last error
	err := wait.PollUntilContextCancel(bounded, interval, true, func(ctx context.Context) (bool, error) {
		current, err := snapshotOf(ctx, c, namespace)
		if err != nil {
			previous, agreed = nil, 0
			if ctx.Err() == nil {
				last = err
			}
			return false, nil
		}
		switch changes := previous.changesTo(current); {
		case previous == nil:
			agreed, last = 0, errors.New("the first read has none before it to agree with")
		case len(changes) > 0:
			agreed, last = 0, errors.New(strings.Join(changes, "; "))
		default:
			agreed++
		}
		previous = current
		return agreed >= settleReads, nil
	})
	if err != nil {
		return nil, fmt.Errorf("after %s, %d reads in a row have not agreed: %w", bound, settleReads, errors.Join(context.Cause(bounded), last))
	}
	return previous, nil
}

func hold(ctx context.Context, c client.Reader, namespace string, window, interval time.Duration, baseline snapshot) error {
	windowed, cancel := within(ctx, window)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-windowed.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		current, err := snapshotOf(windowed, c, namespace)
		if windowed.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if changes := baseline.changesTo(current); len(changes) > 0 {
			return fmt.Errorf("within the window of %s: %s", window, strings.Join(changes, "; "))
		}
	}
}

// Each read of the graph lists the CRDs once, so those lists count the reads.
type scriptedReads struct {
	client.Reader
	n        atomic.Int32
	change   func(read int, kind string, obj *unstructured.Unstructured)
	hangFrom int
	failFrom int
}

func (r *scriptedReads) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if r.failFrom > 0 && int(r.n.Load()) >= r.failFrom {
		return errors.New("the API server is gone")
	}
	if r.hangFrom > 0 && int(r.n.Load()) >= r.hangFrom {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := r.Reader.List(ctx, list, opts...); err != nil {
		return err
	}
	items, ok := list.(*unstructured.UnstructuredList)
	if !ok {
		return nil
	}
	kind := strings.TrimSuffix(items.GetKind(), "List")
	if kind == "CustomResourceDefinition" {
		r.n.Add(1)
	}
	if r.change != nil {
		for i := range items.Items {
			r.change(int(r.n.Load()), kind, &items.Items[i])
		}
	}
	return nil
}

func scripted(change func(read int, kind string, obj *unstructured.Unstructured)) *scriptedReads {
	return &scriptedReads{Reader: newQuickStartNamespace().client(), change: change}
}

func providersEntry(obj *unstructured.Unstructured, change func(*metav1.ManagedFieldsEntry)) {
	entries := obj.GetManagedFields()
	for i := range entries {
		if entries[i].Manager == controller.FieldManager {
			change(&entries[i])
		}
	}
	obj.SetManagedFields(entries)
}

func TestTheStampsHoldWhatTheProviderWritesAndNotWhatLodiaAndEtcdDruidDo(t *testing.T) {
	cases := []struct {
		name    string
		change  func(kind string, obj *unstructured.Unstructured)
		changes string
		failure string
	}{
		{"nothing changes", func(string, *unstructured.Unstructured) {}, "", ""},
		{"etcd-druid rewrites the Etcd's status", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Etcd" {
				obj.SetResourceVersion("rewritten")
			}
		}, "", ""},
		{"Lodia writes the ControlPlane's status", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				obj.SetResourceVersion("written")
			}
		}, "", ""},
		{"Lodia's own entry of managedFields moves", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				entries := obj.GetManagedFields()
				entries[1].Time = &metav1.Time{Time: time.Unix(2000, 0)}
				obj.SetManagedFields(entries)
			}
		}, "", ""},
		{"the provider's apply changes the ControlPlane", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				obj.SetResourceVersion("applied")
				providersEntry(obj, func(e *metav1.ManagedFieldsEntry) { e.Time = &metav1.Time{Time: time.Unix(2000, 0)} })
			}
		}, "ControlPlane w: the managedFields entry of cluster-api-provider-lodia changed", ""},
		{"the provider takes another field of the ControlPlane", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				providersEntry(obj, func(e *metav1.ManagedFieldsEntry) {
					e.FieldsV1 = metav1.NewFieldsV1(`{"f:spec":{"f:other":{}}}`)
				})
			}
		}, "ControlPlane w: the managedFields entry of cluster-api-provider-lodia changed", ""},
		{"Lodia writes the ComponentCredential's status", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ComponentCredential" {
				obj.SetResourceVersion("written")
			}
		}, "", ""},
		{"the provider's apply changes the ComponentCredential", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ComponentCredential" {
				providersEntry(obj, func(e *metav1.ManagedFieldsEntry) { e.Time = &metav1.Time{Time: time.Unix(2000, 0)} })
			}
		}, "ComponentCredential w.cluster-api: the managedFields entry of cluster-api-provider-lodia changed", ""},
		{"a Machine is written", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Machine" {
				obj.SetResourceVersion("written")
			}
		}, "Machine w-md-0-abc-1: the resourceVersion went from 999 to written", ""},
		{"a Secret is written", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Secret" && obj.GetName() == "w-kubeconfig" {
				obj.SetResourceVersion("written")
			}
		}, "Secret w-kubeconfig: the resourceVersion", ""},
		{"Lodia writes a Secret of its own", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Secret" && obj.GetName() == "w.cluster-api.kubeconfig" {
				obj.SetResourceVersion("written")
			}
		}, "", ""},
		{"a Secret of Lodia's is made again", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Secret" && obj.GetName() == "w.cluster-api.kubeconfig" {
				obj.SetUID("another")
			}
		}, "Secret w.cluster-api.kubeconfig: the UID changed", ""},
		{"the LodiaControlPlane is written", func(kind string, obj *unstructured.Unstructured) {
			if kind == "LodiaControlPlane" {
				obj.SetResourceVersion("written")
			}
		}, "LodiaControlPlane w: the resourceVersion", ""},
		{"the Cluster is written", func(kind string, obj *unstructured.Unstructured) {
			if kind == "Cluster" {
				obj.SetResourceVersion("written")
			}
		}, "Cluster w: the resourceVersion", ""},
		{"the ControlPlane has no entry of the provider's", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				obj.SetManagedFields(nil)
			}
		}, "", "ControlPlane w has no entry of cluster-api-provider-lodia in managedFields"},
		{"the ComponentCredential has no entry of the provider's", func(kind string, obj *unstructured.Unstructured) {
			if kind == "ComponentCredential" {
				obj.SetManagedFields(nil)
			}
		}, "", "ComponentCredential w.cluster-api has no entry of cluster-api-provider-lodia in managedFields"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before, err := snapshotOf(t.Context(), scripted(nil), quickStartKey.Namespace)
			requireNoError(t, err)
			after, err := snapshotOf(t.Context(), scripted(func(_ int, kind string, obj *unstructured.Unstructured) { c.change(kind, obj) }), quickStartKey.Namespace)
			requireFailure(t, err, c.failure)
			if err != nil {
				return
			}
			changes := strings.Join(before.changesTo(after), "; ")
			if (c.changes == "") != (changes == "") || !strings.Contains(changes, c.changes) {
				t.Fatalf("the stamps changed by %q, want %q", changes, c.changes)
			}
		})
	}
}

func TestTheStampsSeeAnObjectThatComesOrGoes(t *testing.T) {
	before, err := snapshotOf(t.Context(), scripted(nil), quickStartKey.Namespace)
	requireNoError(t, err)
	q := newQuickStartNamespace()
	q.objects = slices.DeleteFunc(q.objects, func(obj *unstructured.Unstructured) bool {
		return obj.GetName() == "w-md-0-abc-1" && obj.GetKind() == "Secret"
	})
	q.add(object(clusterAPIKind("Machine"), "w-md-0-abc-2"))
	after, err := snapshotOf(t.Context(), q.client(), quickStartKey.Namespace)
	requireNoError(t, err)
	got := strings.Join(before.changesTo(after), "; ")
	for _, want := range []string{"Secret w-md-0-abc-1 is gone", "Machine w-md-0-abc-2 is new"} {
		if !strings.Contains(got, want) {
			t.Errorf("the changes %q lack %q", got, want)
		}
	}
}

func TestSettleReturnsAfterFourReadsInARowThatAgree(t *testing.T) {
	written := func(until int) func(int, string, *unstructured.Unstructured) {
		return func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "Machine" {
				obj.SetResourceVersion(fmt.Sprint(min(read, until)))
			}
		}
	}
	cases := []struct {
		name      string
		change    func(int, string, *unstructured.Unstructured)
		failFrom  int
		wantReads int32
		failure   string
	}{
		{"nothing changes: the first read has none to agree with, and four agree", nil, 0, 5, ""},
		{"a Machine written by the third read: four reads agree after it", written(3), 0, 7, ""},
		{"three agree, then a write, then four agree", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "Machine" {
				obj.SetResourceVersion(fmt.Sprint(map[bool]int{true: 1, false: 2}[read <= 4]))
			}
		}, 0, 9, ""},
		{"a write on every read", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "Machine" {
				obj.SetResourceVersion(fmt.Sprint(read))
			}
		}, 0, 0, "the resourceVersion went from"},
		{"a loop of the provider's on the ControlPlane", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" {
				providersEntry(obj, func(e *metav1.ManagedFieldsEntry) { e.Time = &metav1.Time{Time: time.Unix(int64(read), 0)} })
			}
		}, 0, 0, "the managedFields entry of cluster-api-provider-lodia changed"},
		{"a ControlPlane that Lodia writes on every read", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" || kind == "Etcd" {
				obj.SetResourceVersion(fmt.Sprint(read))
			}
		}, 0, 5, ""},
		{"a read fails", nil, 1, 0, "the API server is gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := scripted(c.change)
			r.failFrom = c.failFrom
			stable, err := settle(t.Context(), r, quickStartKey.Namespace, 500*time.Millisecond, 10*time.Millisecond)
			requireFailure(t, err, c.failure)
			if err != nil {
				requireFailure(t, err, "after 500ms, 4 reads in a row have not agreed")
				requireFailure(t, err, "context deadline exceeded after 500ms")
				return
			}
			if got := r.n.Load(); got != c.wantReads {
				t.Errorf("settled after %d reads, want %d", got, c.wantReads)
			}
			if len(stable) == 0 {
				t.Error("settle returned no snapshot to hold the window against")
			}
		})
	}
}

func TestHoldFailsAtTheFirstChangeAndOtherwiseTakesTheWholeWindow(t *testing.T) {
	const interval, window = 250 * time.Millisecond, 5*250*time.Millisecond + 125*time.Millisecond
	baseline, err := snapshotOf(t.Context(), scripted(nil), quickStartKey.Namespace)
	requireNoError(t, err)
	cases := []struct {
		name               string
		change             func(read int, kind string, obj *unstructured.Unstructured)
		hangFrom, failFrom int
		failure            string
	}{
		{"nothing changes", nil, 0, 0, ""},
		{"Lodia and etcd-druid write on every read", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "Etcd" || kind == "ControlPlane" {
				obj.SetResourceVersion(fmt.Sprint(read))
			}
		}, 0, 0, ""},
		{"a read that the end of the window cuts short", nil, 3, 0, ""},
		{"a Machine is written on the third read", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "Machine" && read >= 3 {
				obj.SetResourceVersion("written")
			}
		}, 0, 0, "Machine w-md-0-abc-1: the resourceVersion"},
		{"the provider's apply changes the ControlPlane on the third read", func(read int, kind string, obj *unstructured.Unstructured) {
			if kind == "ControlPlane" && read >= 3 {
				providersEntry(obj, func(e *metav1.ManagedFieldsEntry) { e.Time = &metav1.Time{Time: time.Unix(int64(read), 0)} })
			}
		}, 0, 0, "the managedFields entry of cluster-api-provider-lodia changed"},
		{"a read fails on the third", nil, 0, 2, "the API server is gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := scripted(c.change)
			r.hangFrom, r.failFrom = c.hangFrom, c.failFrom
			start := time.Now()
			err := hold(t.Context(), r, quickStartKey.Namespace, window, interval, baseline)
			requireFailure(t, err, c.failure)
			switch took := time.Since(start); {
			case c.failure == "" && took < window:
				t.Errorf("the window ended after %s, before its %s", took, window)
			case c.failure != "" && took >= window:
				t.Errorf("the change was found after %s, not at the first read that saw it", took)
			}
		})
	}
}

func TestTheStabilityChecksReadAsOftenAndAsLongAsClusterAPIsDo(t *testing.T) {
	if span := settleReads * settleInterval; span < time.Minute {
		t.Errorf("%d reads %s apart agree over %s, less than the minute that Cluster API's four reads 15 seconds apart do", settleReads, settleInterval, span)
	}
	if holdInterval > 5*time.Second {
		t.Errorf("the window is read every %s, less often than Cluster API's 5 seconds", holdInterval)
	}
	if bounds.Stable < holdWindow {
		t.Errorf("the window of step 23 is %s, shorter than Cluster API's %s", bounds.Stable, holdWindow)
	}
}

func TestWithinEndsItsContextAtItsBoundWithACauseThatNamesIt(t *testing.T) {
	bounded, cancel := within(t.Context(), 20*time.Millisecond)
	defer cancel()
	<-bounded.Done()
	if err := bounded.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the context ended with %v", err)
	}
	if cause := context.Cause(bounded); !errors.Is(cause, context.DeadlineExceeded) || cause.Error() != "context deadline exceeded after 20ms" {
		t.Errorf("the cause of the end is %v, want the deadline and the bound", cause)
	}
}

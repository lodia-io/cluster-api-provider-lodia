// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

var (
	shownCommands = regexp.MustCompile("(?ms)^    ```sh\n(.*?\n)    ```$")
	listIndent    = regexp.MustCompile("(?m)^    ")
)

type handoverCommands struct{ save, release, create, unpause string }

func handoverOf(key client.ObjectKey) (*handoverCommands, error) {
	raw, err := os.ReadFile(filepath.Join(root, "docs", "delete.md"))
	if err != nil {
		return nil, err
	}
	_, section, _ := strings.Cut(string(raw), "\n## Hand the ControlPlane over\n")
	section, _, _ = strings.Cut(section, "\n## ")
	var commands []string
	for _, block := range shownCommands.FindAllStringSubmatch(section, -1) {
		commands = append(commands, strings.NewReplacer("-n demo", "-n "+key.Namespace, "demo", key.Name).Replace(listIndent.ReplaceAllString(block[1], "")))
	}
	if len(commands) != 4 {
		return nil, fmt.Errorf("docs/delete.md hands a ControlPlane over in %d blocks of commands, want 4", len(commands))
	}
	return &handoverCommands{save: commands[0], release: commands[1], create: commands[2], unpause: commands[3]}, nil
}

func requireUnconfirmed(ctx context.Context, k8s client.Reader, key client.ObjectKey) error {
	lcp, cp := &v1alpha1.LodiaControlPlane{}, &lodiav1alpha1.ControlPlane{}
	if err := errors.Join(k8s.Get(ctx, key, lcp), k8s.Get(ctx, key, cp)); err != nil {
		return err
	}
	if c := meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.DeletingCondition); c == nil || c.Reason != v1alpha1.DeletionNotConfirmedReason {
		return fmt.Errorf("the Deleting of the LodiaControlPlane is %+v, want %s", c, v1alpha1.DeletionNotConfirmedReason)
	}
	if !slices.Equal(lcp.Finalizers, []string{v1alpha1.Finalizer}) {
		return fmt.Errorf("the LodiaControlPlane has the finalizers %v, want the provider's alone", lcp.Finalizers)
	}
	if _, confirmed := cp.Annotations[lodiav1alpha1.DeletionConfirmedAnnotation]; confirmed || !cp.DeletionTimestamp.IsZero() {
		return fmt.Errorf("the ControlPlane is confirmed or deleted: annotations %v, deletion %v", cp.Annotations, cp.DeletionTimestamp)
	}
	return nil
}

func runningOf(ctx context.Context, k8s client.Reader, key client.ObjectKey) (snapshot, error) {
	cp, pods := &lodiav1alpha1.ControlPlane{}, &corev1.PodList{}
	if err := errors.Join(k8s.Get(ctx, key, cp), k8s.List(ctx, pods, client.InNamespace(key.Namespace))); err != nil {
		return nil, err
	}
	if len(pods.Items) == 0 {
		return nil, fmt.Errorf("namespace %s has no pod, so nothing would show a restart", key.Namespace)
	}
	stamps := snapshot{"ControlPlane " + cp.Name: {"UID or the generation", fmt.Sprintf("%s at %d", cp.UID, cp.Generation)}}
	for _, pod := range pods.Items {
		stamps["Pod "+pod.Name] = stamp{"UID", string(pod.UID)}
		for _, c := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
			stamps["container "+c.Name+" of Pod "+pod.Name] = stamp{"count of restarts", strconv.Itoa(int(c.RestartCount))}
		}
	}
	return stamps, nil
}

func TestTheGuideHandsAControlPlaneOverWithItsOwnerOffBeforeTheFinalizer(t *testing.T) {
	commands, err := handoverOf(client.ObjectKey{Namespace: "capi-join", Name: "w"})
	requireNoError(t, err)
	for _, c := range []struct{ step, commands, want string }{
		{"save", commands.save, "kubectl -n capi-join get lodiacontrolplane w -o yaml > old.yaml &&\n  kubectl patch --local -f old.yaml "},
		{"release", commands.release, `kubectl -n capi-join patch controlplane w --type merge -p '{"metadata":{"ownerReferences":null}}' &&` + "\n  kubectl -n capi-join patch lodiacontrolplane w "},
		{"create", commands.create, "kubectl create -f new.yaml\nkubectl -n capi-join patch lodiacontrolplane w --type merge -p '{\"metadata\":{\"finalizers\":[\"" + v1alpha1.Finalizer + "\"]}}' &&\n  kubectl -n capi-join patch controlplane w --type merge -p \"\nmetadata:\n  ownerReferences:\n"},
		{"unpause", commands.unpause, `kubectl -n capi-join patch lodiacontrolplane w --subresource=status --type merge -p '{"status":{"externalManagedControlPlane":true}}' &&` +
			"\n" + `  kubectl -n capi-join patch cluster w --type merge -p '{"spec":{"paused":false}}' &&` + "\n  kubectl -n capi-join wait lodiacontrolplane w "},
	} {
		if !strings.HasPrefix(c.commands, c.want) || strings.Contains(c.commands, "demo") {
			t.Errorf("the commands that %s are\n%s\nwant them to begin with\n%s\nand to name no demo", c.step, c.commands, c.want)
		}
	}
}

func deletedAlone() (*v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane) {
	lcp := &v1alpha1.LodiaControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: scaleKey.Name, Finalizers: []string{v1alpha1.Finalizer}, DeletionTimestamp: new(metav1.Now())}}
	lcp.Status.Conditions = []metav1.Condition{{Type: clusterv1.DeletingCondition, Status: metav1.ConditionTrue, Reason: v1alpha1.DeletionNotConfirmedReason}}
	cp := &lodiav1alpha1.ControlPlane{ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: scaleKey.Name, UID: "cp", Generation: 2, Finalizers: []string{lodiav1alpha1.DatastoreFinalizer}}}
	return lcp, cp
}

func TestAnUnconfirmedDeletionHoldsTheProvidersFinalizerAloneAndLeavesTheControlPlane(t *testing.T) {
	cases := []struct {
		name    string
		change  func(*v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane)
		failure string
	}{
		{"deleted alone", func(*v1alpha1.LodiaControlPlane, *lodiav1alpha1.ControlPlane) {}, ""},
		{"another reason", func(lcp *v1alpha1.LodiaControlPlane, _ *lodiav1alpha1.ControlPlane) {
			lcp.Status.Conditions[0].Reason = v1alpha1.WaitingForControlPlaneDeletionReason
		}, "want " + v1alpha1.DeletionNotConfirmedReason},
		{"no word yet", func(lcp *v1alpha1.LodiaControlPlane, _ *lodiav1alpha1.ControlPlane) { lcp.Status.Conditions = nil }, "Deleting of the LodiaControlPlane is nil"},
		{"the garbage collector's finalizer beside the provider's", func(lcp *v1alpha1.LodiaControlPlane, _ *lodiav1alpha1.ControlPlane) {
			lcp.Finalizers = append(lcp.Finalizers, metav1.FinalizerDeleteDependents)
		}, "want the provider's alone"},
		{"a confirmed ControlPlane", func(_ *v1alpha1.LodiaControlPlane, cp *lodiav1alpha1.ControlPlane) {
			cp.Annotations = map[string]string{lodiav1alpha1.DeletionConfirmedAnnotation: "true"}
		}, "is confirmed or deleted"},
		{"a ControlPlane that is being deleted", func(_ *v1alpha1.LodiaControlPlane, cp *lodiav1alpha1.ControlPlane) {
			cp.DeletionTimestamp = new(metav1.Now())
		}, "is confirmed or deleted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lcp, cp := deletedAlone()
			c.change(lcp, cp)
			requireFailure(t, requireUnconfirmed(t.Context(), managementOf(lcp, cp), scaleKey), c.failure)
		})
	}
	lcp, cp := deletedAlone()
	requireFailure(t, requireUnconfirmed(t.Context(), managementOf(lcp), scaleKey), "not found")
	requireFailure(t, requireUnconfirmed(t.Context(), managementOf(cp), scaleKey), "not found")
}

func TestTheStampsOfARunningControlPlaneSeeEachRestartAndEachNewPod(t *testing.T) {
	cases := []struct {
		name    string
		change  func(*lodiav1alpha1.ControlPlane, *corev1.Pod)
		changes string
	}{
		{"nothing changes", func(*lodiav1alpha1.ControlPlane, *corev1.Pod) {}, ""},
		{"Lodia writes the status", func(cp *lodiav1alpha1.ControlPlane, pod *corev1.Pod) {
			cp.Status.ObservedGeneration, pod.Status.Phase = new(int64(2)), corev1.PodPending
		}, ""},
		{"a new ControlPlane", func(cp *lodiav1alpha1.ControlPlane, _ *corev1.Pod) { cp.UID = "another" }, "ControlPlane w: the UID or the generation changed"},
		{"another spec", func(cp *lodiav1alpha1.ControlPlane, _ *corev1.Pod) { cp.Generation++ }, "ControlPlane w: the UID or the generation changed"},
		{"a new pod of the same name", func(_ *lodiav1alpha1.ControlPlane, pod *corev1.Pod) { pod.UID = "another" }, "Pod w-etcd-0: the UID changed"},
		{"a pod of another name", func(_ *lodiav1alpha1.ControlPlane, pod *corev1.Pod) { pod.Name = "w-etcd-1" }, "Pod w-etcd-1 is new"},
		{"a restart", func(_ *lodiav1alpha1.ControlPlane, pod *corev1.Pod) { pod.Status.ContainerStatuses[0].RestartCount++ }, "container etcd of Pod w-etcd-0: the count of restarts changed"},
		{"a restart of a sidecar", func(_ *lodiav1alpha1.ControlPlane, pod *corev1.Pod) {
			pod.Status.InitContainerStatuses[0].RestartCount++
		}, "container tunnel of Pod w-etcd-0: the count of restarts changed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at := func(change func(*lodiav1alpha1.ControlPlane, *corev1.Pod)) snapshot {
				_, cp := deletedAlone()
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: scaleKey.Namespace, Name: "w-etcd-0", UID: "pod"}}
				pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "tunnel", RestartCount: 1}}
				pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "etcd"}}
				change(cp, pod)
				stamps, err := runningOf(t.Context(), managementOf(cp, pod), scaleKey)
				requireNoError(t, err)
				return stamps
			}
			changes := strings.Join(at(cases[0].change).changesTo(at(c.change)), "; ")
			if (c.changes == "") != (changes == "") || !strings.Contains(changes, c.changes) {
				t.Fatalf("the stamps changed by %q, want %q", changes, c.changes)
			}
		})
	}
	_, cp := deletedAlone()
	_, err := runningOf(t.Context(), managementOf(cp), scaleKey)
	requireFailure(t, err, "has no pod")
}

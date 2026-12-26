// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

func TestANameLodiaRefusesIsReportedAndNothingIsCreated(t *testing.T) {
	ns := namespace(t)
	startManager(t, ns)
	name := strings.Repeat("a", 33)
	cluster, lcp := create(t, ns, name)
	lodiaSecrets(t, cluster, nil)

	eventually(t, func() error {
		get(t, lcp)
		return ready(lcp, metav1.ConditionFalse, v1alpha1.RefusedReason, "the name must be at most 32 lowercase letters, digits and dashes, begin with a letter and not end in a dash")
	})
	absent(t, controlPlaneOf(cluster), secretOf(cluster, secret.Kubeconfig), secretOf(cluster, secret.ClusterCA))
}

func TestInitializationWaitsForTheCredentialsSecret(t *testing.T) {
	cluster, lcp, cp, r := createdControlPlane(t, "omega")
	setReady(t, cp)
	passes(t, r, lcp)
	get(t, lcp)
	if i := lcp.Status.Initialization.ControlPlaneInitialized; i != nil {
		t.Errorf("initialized without the credential's Secret: %+v", lcp.Status)
	}
	if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
		t.Error(err)
	}

	lodiaSecrets(t, cluster, ownedBy(cp))
	passes(t, r, lcp)
	get(t, lcp)
	initialized(t, lcp)

	if err := k8s.Delete(t.Context(), credentialSecretOf(cluster)); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	initialized(t, lcp)
}

func TestReadyAtAnOlderGenerationInitializes(t *testing.T) {
	cluster, lcp, cp, r := createdControlPlane(t, "older-generation")
	setReady(t, cp)
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	passes(t, r, lcp)
	get(t, cp)
	if c := meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady); c == nil || c.ObservedGeneration == cp.Generation {
		t.Fatalf("Ready %+v at generation %d", c, cp.Generation)
	}

	lodiaSecrets(t, cluster, ownedBy(cp))
	passes(t, r, lcp)
	get(t, lcp)
	initialized(t, lcp)
}

func TestAForbiddenWriteIsReportedAsRefused(t *testing.T) {
	for object, target := range map[string]func(obj runtime.ApplyConfiguration) bool{
		"ControlPlane psi":                    isControlPlaneApply,
		"ComponentCredential psi.cluster-api": isCredentialApply,
		"Secret psi-ca":                       func(obj runtime.ApplyConfiguration) bool { return isSecretApply(obj, "psi-ca") },
	} {
		t.Run(object, func(t *testing.T) {
			_, lcp, _, _, _ := readyControlPlane(t, "psi")
			forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "objects"}, "x", errors.New("the namespace is terminating"))
			r := direct(t, interceptor.Funcs{
				Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
					if target(obj) {
						return forbidden
					}
					return c.Apply(ctx, obj, opts...)
				},
			})
			if err := pass(t.Context(), r, lcp); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "apply "+object+": ") {
				t.Fatalf("the pass returned %v, want the refusal of %s", err, object)
			}
			get(t, lcp)
			if err := ready(lcp, metav1.ConditionFalse, v1alpha1.RefusedReason, "the API server refuses "+object+": "+forbidden.Error()); err != nil {
				t.Error(err)
			}
			available(t, lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReachable)
		})
	}
}

func TestARefusalOfSeveralFieldsIsWrittenOnce(t *testing.T) {
	_, lcp := create(t, namespace(t), "several", func(c *clusterv1.Cluster, _ *v1alpha1.LodiaControlPlane) {
		c.Spec.ClusterNetwork.Services.CIDRBlocks = []string{"10.128.0.1/12"}
		c.Spec.ClusterNetwork.Pods.CIDRBlocks = []string{"192.168.0.1/16"}
	})
	r := direct(t, interceptor.Funcs{})
	untilBlockMove(t, r, lcp)

	var written string
	for try := range 10 {
		if err := pass(t.Context(), r, lcp); !apierrors.IsInvalid(err) {
			t.Fatalf("the pass returned %v, want the refusal", err)
		}
		get(t, lcp)
		for _, name := range []string{"podCIDRs", "serviceCIDRs"} {
			if err := ready(lcp, metav1.ConditionFalse, v1alpha1.RefusedReason, "spec.networking."+name+"[0]: Invalid value"); err != nil {
				t.Fatal(err)
			}
		}
		if try > 0 && lcp.ResourceVersion != written {
			t.Fatalf("try %d wrote the status again: %q", try, condition(lcp, clusterv1.ReadyCondition).Message)
		}
		written = lcp.ResourceVersion
	}
}

func TestAnEditWhoseApplyFailsTakesReadyFromTrueUntilOneSucceeds(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "unwritten")
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	tries := 0
	failing := direct(t, interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			if isControlPlaneApply(obj) {
				tries++
				return apierrors.NewInternalError(fmt.Errorf("failed calling webhook: try %d", tries))
			}
			return c.Apply(ctx, obj, opts...)
		},
	})
	fails := func() {
		t.Helper()
		if err := pass(t.Context(), failing, lcp); !apierrors.IsInternalError(err) {
			t.Fatalf("the pass returned %v, want the failure", err)
		}
		get(t, lcp)
	}

	var written string
	for try := range 3 {
		fails()
		if err := ready(lcp, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved,
			"the last apply of ControlPlane unwritten failed, so it may lack your last edit; the provider tries again"); err != nil {
			t.Fatal(err)
		}
		if try > 0 && lcp.ResourceVersion != written {
			t.Fatalf("try %d wrote the status again", try)
		}
		written = lcp.ResourceVersion
	}
	available(t, lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReachable)

	for _, own := range []metav1.Condition{
		{Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonSchedulerNotLeading, Message: "the scheduler does not lead"},
		{Status: metav1.ConditionUnknown, Reason: lodiav1alpha1.ReasonReconciling, Message: "nothing is known yet"},
	} {
		own.Type, own.ObservedGeneration = lodiav1alpha1.ConditionReady, cp.Generation
		get(t, cp)
		meta.SetStatusCondition(&cp.Status.Conditions, own)
		if err := k8s.Status().Update(t.Context(), cp); err != nil {
			t.Fatal(err)
		}
		fails()
		if err := ready(lcp, own.Status, own.Reason, own.Message); err != nil {
			t.Error(err)
		}
	}

	passes(t, r, lcp)
	get(t, cp)
	if cp.Spec.Version != "v1.35.9" {
		t.Fatalf("version %s", cp.Spec.Version)
	}
	setReady(t, cp)
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
		t.Error(err)
	}
}

func TestAControlPlaneWithNoStatusIsNotYetReported(t *testing.T) {
	cluster, lcp := create(t, namespace(t), "no-status")
	r := direct(t, interceptor.Funcs{})
	untilBlockMove(t, r, lcp)
	passes(t, r, lcp)
	get(t, controlPlaneOf(cluster))

	get(t, lcp)
	if err := ready(lcp, metav1.ConditionUnknown, conditions.NotYetReportedReason, "waiting for Lodia to report Ready of ControlPlane no-status"); err != nil {
		t.Error(err)
	}
	available(t, lcp, metav1.ConditionUnknown, conditions.NotYetReportedReason)
}

func TestReadyIsMirroredOnlyAtTheCurrentGeneration(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "lambda")
	if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
		t.Fatal(err)
	}

	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	passes(t, r, lcp)
	get(t, cp)
	if cp.Generation != 2 || cp.Spec.Version != "v1.35.9" {
		t.Fatalf("generation %d, version %s", cp.Generation, cp.Spec.Version)
	}
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "does not cover its last edit yet"); err != nil {
		t.Error(err)
	}
	available(t, lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReachable)
	initialized(t, lcp)

	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
		Type: lodiav1alpha1.ConditionReachable, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonExternalProbeFailed,
		Message: "the public endpoint does not answer", ObservedGeneration: 1,
	})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	available(t, lcp, metav1.ConditionFalse, lodiav1alpha1.ReasonExternalProbeFailed)

	setReady(t, cp)
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
		t.Error(err)
	}
}

func TestARefusedEditOverATenantThatServesIsNamedInReadyUntilItEnds(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "refused-edit")
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	passes(t, r, lcp)
	get(t, cp)
	if cp.Generation != 2 {
		t.Fatalf("generation %d", cp.Generation)
	}
	const refusal = "the API server refuses Deployment refused-edit-apiserver: spec.template.spec.containers[0].args: Invalid value"
	now := metav1.Now()
	for _, c := range []metav1.Condition{
		{Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonRefused, Message: "APIServerReady: " + refusal, ObservedGeneration: 1, LastTransitionTime: now},
		{Type: lodiav1alpha1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonFailed, Message: "APIServerReady: Refused: " + refusal, ObservedGeneration: 2, LastTransitionTime: now},
	} {
		meta.SetStatusCondition(&cp.Status.Conditions, c)
	}
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, "APIServerReady: Refused: "+refusal); err != nil {
		t.Error(err)
	}
	mirrored(t, condition(lcp, clusterv1.AvailableCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReachable))
	initialized(t, lcp)

	get(t, cp)
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: lodiav1alpha1.ReasonReady, Message: "every readiness condition is True", ObservedGeneration: 2})
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonIdle, Message: "no upgrade, rotation or hibernation is running", ObservedGeneration: 2})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	mirrored(t, condition(lcp, clusterv1.ReadyCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady))
}

func TestAnotherAddressInTheClusterIsSaidInReadyUntilItIsPutRight(t *testing.T) {
	cluster, lcp, _, _ := settledCluster(t, "elsewhere")
	names := func(port int32) {
		t.Helper()
		before := cluster.DeepCopy()
		cluster.Spec.ControlPlaneEndpoint = clusterv1.APIEndpoint{Host: "203.0.113.10", Port: port}
		if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
	}
	says := func(status metav1.ConditionStatus, reason, message string) {
		t.Helper()
		eventually(t, func() error {
			get(t, lcp)
			return ready(lcp, status, reason, message)
		})
	}

	names(6443)
	says(metav1.ConditionFalse, v1alpha1.EndpointMismatchReason, "is 203.0.113.10:6443, and the API answers at 203.0.113.10:31443:")

	names(31443)
	says(metav1.ConditionTrue, lodiav1alpha1.ReasonReady, "")
}

func TestADeletingControlPlanesDeletingIsMirroredOverTheFailureBeforeTheDelete(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "deleting-failed")
	before := cp.DeepCopy()
	cp.Finalizers = append(cp.Finalizers, lodiav1alpha1.DatastoreFinalizer)
	if err := k8s.Patch(t.Context(), cp, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	const failure = "APIServerReady: Refused: the API server refuses Deployment deleting-failed-apiserver: spec.template.spec.containers[0].args: Invalid value"
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonFailed, Message: failure, ObservedGeneration: cp.Generation})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, failure); err != nil {
		t.Fatal(err)
	}

	if err := confirmedDelete(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	get(t, cp)
	if cp.DeletionTimestamp.IsZero() || cp.Generation != 2 {
		t.Fatalf("deletion %v at generation %d", cp.DeletionTimestamp, cp.Generation)
	}
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "does not cover its last edit yet"); err != nil {
		t.Error(err)
	}
	get(t, cp)
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonDeleting, Message: "the ControlPlane is being deleted", ObservedGeneration: cp.Generation})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	passes(t, r, lcp)
	get(t, lcp)
	mirrored(t, condition(lcp, clusterv1.ReadyCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReady))
	mirrored(t, condition(lcp, clusterv1.AvailableCondition), meta.FindStatusCondition(cp.Status.Conditions, lodiav1alpha1.ConditionReachable))
}

func TestTheVersionIsLodiasAndFollowsItPastTheFirstCopy(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "lambda-version")
	reported := func(version string) {
		t.Helper()
		passes(t, r, lcp)
		get(t, lcp)
		if lcp.Status.Version != version || len(lcp.Status.Versions) != 1 || lcp.Status.Versions[0].Version != version {
			t.Errorf("version %q, versions %+v, want %s", lcp.Status.Version, lcp.Status.Versions, version)
		}
	}
	runs := func(version string) {
		t.Helper()
		get(t, cp)
		cp.Status.Kubernetes.Version = version
		if err := k8s.Status().Update(t.Context(), cp); err != nil {
			t.Fatal(err)
		}
	}
	reported("v1.35.8")

	runs("v1.35.9")
	reported("v1.35.9")
	runs("v1.35.8")
	reported("v1.35.8")

	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = "v1.35.9" })
	reported("v1.35.8")

	runs("v1.35.9")
	reported("v1.35.9")
}

func TestANewMinorVersionCanBeGivenUpUntilTheControlPlaneMovesToIt(t *testing.T) {
	_, lcp, cp, r, _ := readyControlPlane(t, "given-up")
	asks := func(version string) {
		t.Helper()
		updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Version = version })
	}
	taken := func(version string) {
		t.Helper()
		asks(version)
		passes(t, r, lcp)
		get(t, cp)
		if cp.Spec.Version != version {
			t.Fatalf("the ControlPlane asks for %s, want %s", cp.Spec.Version, version)
		}
	}
	movesTo := func(version string) {
		t.Helper()
		setReady(t, cp)
		cp.Status.Target = &lodiav1alpha1.Target{Version: version}
		if err := k8s.Status().Update(t.Context(), cp); err != nil {
			t.Fatal(err)
		}
	}

	get(t, cp)
	movesTo("v1.35.8")
	taken("v1.36.4")
	taken("v1.35.8")

	taken("v1.36.4")
	movesTo("v1.36.4")
	asks("v1.35.8")
	if err := pass(t.Context(), r, lcp); !apierrors.IsInvalid(err) {
		t.Fatalf("the pass returned %v, want the refusal", err)
	}
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionFalse, v1alpha1.RefusedReason, "the minor version cannot go below that of status.target.version"); err != nil {
		t.Error(err)
	}

	asks("v1.36.4")
	passes(t, r, lcp)
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, ""); err != nil {
		t.Error(err)
	}
}

func reportVersion(t *testing.T, lcp *v1alpha1.LodiaControlPlane, version string) {
	t.Helper()
	lcp.Status.ExternalManagedControlPlane = new(true)
	lcp.Status.Version = version
	if err := k8s.Status().Update(t.Context(), lcp); err != nil {
		t.Fatal(err)
	}
}

func TestAnOlderMinorVersionIsRefusedOnceTheControlPlaneRunsTheNewerOne(t *testing.T) {
	for name, edit := range map[string]struct {
		asked   string
		runs    *string
		next    string
		refused bool
	}{
		"before the provider reports anything":                    {asked: "v1.36.4", next: "v1.35.8"},
		"before Lodia reports a version":                          {asked: "v1.36.4", runs: new(""), next: "v1.35.8"},
		"while the upgrade runs":                                  {asked: "v1.36.4", runs: new("v1.35.8"), next: "v1.35.8"},
		"while the first of two steps runs, to where it began":    {asked: "v1.37.2", runs: new("v1.35.8"), next: "v1.35.8"},
		"while the first of two steps runs, to its end":           {asked: "v1.37.2", runs: new("v1.35.8"), next: "v1.36.9"},
		"after the first of two steps, to its end":                {asked: "v1.37.2", runs: new("v1.36.9"), next: "v1.36.9"},
		"after the first of two steps, to where it began":         {asked: "v1.37.2", runs: new("v1.36.9"), next: "v1.35.8", refused: true},
		"after the upgrade":                                       {asked: "v1.36.4", runs: new("v1.36.4"), next: "v1.35.8", refused: true},
		"after the upgrade, to an older patch":                    {asked: "v1.36.4", runs: new("v1.36.4"), next: "v1.36.2"},
		"where an older one stands already, to the newer one":     {asked: "v1.35.8", runs: new("v1.36.4"), next: "v1.36.4"},
		"where an older one stands already, to another older one": {asked: "v1.35.8", runs: new("v1.36.4"), next: "v1.35.9", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, lcp := create(t, namespace(t), "older", func(_ *clusterv1.Cluster, l *v1alpha1.LodiaControlPlane) { l.Spec.Version = edit.asked })
			if edit.runs != nil {
				reportVersion(t, lcp, *edit.runs)
			}

			before := lcp.DeepCopy()
			lcp.Spec.Version = edit.next
			err := k8s.Patch(t.Context(), lcp, client.MergeFrom(before))
			if !edit.refused && err != nil {
				t.Errorf("the edit returned %v", err)
			}
			if edit.refused && (!apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "spec.version: Invalid value: the minor version cannot go below that of status.version")) {
				t.Errorf("the edit returned %v, want the refusal", err)
			}
		})
	}
}

func TestAVersionThatIsTooLowHoldsBackNoOtherWrite(t *testing.T) {
	_, lcp := create(t, namespace(t), "too-low")
	reportVersion(t, lcp, "v1.36.4")

	reportVersion(t, lcp, "v1.36.5")
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Spec.Health.HoldControllerManager = new(true) })
	updateSpec(t, lcp, func(l *v1alpha1.LodiaControlPlane) { l.Annotations = map[string]string{"example.com/note": "kept"} })
}

func TestARefusedChangeStillCopiesAndReports(t *testing.T) {
	cluster, lcp, cp, r, _ := readyControlPlane(t, "mu")

	before := cluster.DeepCopy()
	cluster.Spec.ClusterNetwork.Services.CIDRBlocks = []string{"10.200.0.0/16"}
	if err := k8s.Patch(t.Context(), cluster, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	get(t, cp)
	meta.SetStatusCondition(&cp.Status.Conditions, metav1.Condition{
		Type: lodiav1alpha1.ConditionReachable, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonExternalProbeFailed,
		Message: "the public endpoint does not answer", ObservedGeneration: cp.Generation,
	})
	if err := k8s.Status().Update(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	renewed := credentialSecretOf(cluster)
	get(t, renewed)
	renewed.Data[lodiav1alpha1.ValueKey] = []byte("a renewed kubeconfig")
	if err := k8s.Update(t.Context(), renewed); err != nil {
		t.Fatal(err)
	}

	if err := pass(t.Context(), r, lcp); !apierrors.IsInvalid(err) {
		t.Fatalf("the pass returned %v, want the refusal", err)
	}
	get(t, lcp)
	if err := ready(lcp, metav1.ConditionFalse, v1alpha1.RefusedReason, "networking is immutable"); err != nil {
		t.Error(err)
	}
	available(t, lcp, metav1.ConditionFalse, lodiav1alpha1.ReasonExternalProbeFailed)
	copied := secretOf(cluster, secret.Kubeconfig)
	get(t, copied)
	if string(copied.Data[secret.KubeconfigDataName]) != "a renewed kubeconfig" {
		t.Errorf("the kubeconfig did not follow the renewal: %s", copied.Data[secret.KubeconfigDataName])
	}
}

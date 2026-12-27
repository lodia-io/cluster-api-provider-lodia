// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	lodiav1alpha1 "go.lodia.io/lodia/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"go.lodia.io/cluster-api-provider-lodia/api/v1alpha1"
)

type verdict struct {
	Status          metav1.ConditionStatus
	Reason, Message string
}

type reported struct {
	Endpoint         clusterv1.APIEndpoint
	Initialized      *bool
	Version          string
	Versions         []string
	Ready, Available verdict
}

func reportedBy(lcp *v1alpha1.LodiaControlPlane) reported {
	out := reported{Endpoint: lcp.Spec.ControlPlaneEndpoint, Initialized: lcp.Status.Initialization.ControlPlaneInitialized, Version: lcp.Status.Version}
	for _, v := range lcp.Status.Versions {
		out.Versions = append(out.Versions, v.Version)
	}
	if c := meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.ReadyCondition); c != nil {
		out.Ready = verdict{c.Status, c.Reason, c.Message}
	}
	if c := meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.AvailableCondition); c != nil {
		out.Available = verdict{c.Status, c.Reason, c.Message}
	}
	return out
}

func TestTheControlPlaneStatusIsReportedToTheLodiaControlPlane(t *testing.T) {
	apiServer := lodiav1alpha1.EndpointStatus{APIServer: lodiav1alpha1.HostPort{Host: "203.0.113.10", Port: 31443}}
	condition := func(conditionType string, status metav1.ConditionStatus, reason, message string, generation int64) metav1.Condition {
		return metav1.Condition{Type: conditionType, Status: status, Reason: reason, Message: message, ObservedGeneration: generation}
	}
	ready := func(generation int64) metav1.Condition {
		return condition(lodiav1alpha1.ConditionReady, metav1.ConditionTrue, lodiav1alpha1.ReasonReady, "every readiness condition is True", generation)
	}
	reachable := func(generation int64) metav1.Condition {
		return condition(lodiav1alpha1.ConditionReachable, metav1.ConditionTrue, lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz", generation)
	}
	const refusal = "the API server refuses Deployment cp-apiserver: spec.template.spec.containers[0].args: Invalid value"
	refusedReady := func(generation int64) metav1.Condition {
		return condition(lodiav1alpha1.ConditionReady, metav1.ConditionTrue, lodiav1alpha1.ReasonRefused, "APIServerReady: "+refusal, generation)
	}
	progressing := func(status metav1.ConditionStatus, reason string, generation int64) metav1.Condition {
		return condition(lodiav1alpha1.ConditionProgressing, status, reason, "APIServerReady: Refused: "+refusal, generation)
	}
	const notLeading = "ControllersLeading: Lease kube-system/kube-scheduler was last renewed 10m ago; also AddonsApplied (Refused)"
	schedulerDown := func(generation int64) metav1.Condition {
		return condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, lodiav1alpha1.ReasonSchedulerNotLeading, notLeading, generation)
	}
	trueVerdict := func(reason, message string) verdict { return verdict{metav1.ConditionTrue, reason, message} }
	notObserved := verdict{metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "Ready of ControlPlane cp does not cover its last edit yet"}
	reached := trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz")
	mirroredReady := trueVerdict(lodiav1alpha1.ReasonReady, "every readiness condition is True")
	notYetReady := verdict{metav1.ConditionUnknown, conditions.NotYetReportedReason, "waiting for Lodia to report Ready of ControlPlane cp"}
	notYetReachable := verdict{metav1.ConditionUnknown, conditions.NotYetReportedReason, "waiting for Lodia to report Reachable of ControlPlane cp"}
	initialized := new(true)
	previous := &v1alpha1.LodiaControlPlane{
		Spec: v1alpha1.LodiaControlPlaneSpec{ControlPlaneEndpoint: clusterv1.APIEndpoint{Host: "198.51.100.1", Port: 6443}},
		Status: v1alpha1.LodiaControlPlaneStatus{
			Initialization: v1alpha1.LodiaControlPlaneInitializationStatus{ControlPlaneInitialized: initialized},
			Version:        "v1.35.8",
			Versions:       []clusterv1.StatusVersion{{Version: "v1.35.8"}},
		},
	}

	answering := clusterv1.APIEndpoint{Host: "203.0.113.10", Port: 31443}
	another := clusterv1.APIEndpoint{Host: "10.96.1.159", Port: 31443}
	alpha := []lodiav1alpha1.Hostname{"api.alpha.example.com"}
	at := func(api clusterv1.APIEndpoint, lodia ...metav1.Condition) lodiav1alpha1.ControlPlaneStatus {
		return lodiav1alpha1.ControlPlaneStatus{
			Endpoint:   lodiav1alpha1.EndpointStatus{APIServer: lodiav1alpha1.HostPort{Host: api.Host, Port: api.Port}},
			Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"},
			Conditions: lodia,
		}
	}
	serving := at(answering, ready(2), reachable(2))
	over := func(api clusterv1.APIEndpoint, initialized *bool, readyIs verdict) reported {
		return reported{Endpoint: api, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"}, Ready: readyIs, Available: reached}
	}
	mismatch := func(cluster, api string) verdict {
		return verdict{metav1.ConditionFalse, v1alpha1.EndpointMismatchReason,
			"spec.controlPlaneEndpoint of Cluster demo is " + cluster + ", and the API answers at " + api + ": new nodes call the wrong address"}
	}
	anotherHost := mismatch("10.96.1.159:31443", "203.0.113.10:31443")
	ipv6 := clusterv1.APIEndpoint{Host: "2001:db8::1", Port: 443}
	byName := clusterv1.APIEndpoint{Host: "api.example.com", Port: 443}
	otherName := clusterv1.APIEndpoint{Host: "api.other.example.com", Port: 443}

	type reportCase struct {
		name       string
		before     *v1alpha1.LodiaControlPlane
		generation int64
		cluster    clusterv1.APIEndpoint
		certSANs   []lodiav1alpha1.Hostname
		status     lodiav1alpha1.ControlPlaneStatus
		copied     bool
		want       reported
	}
	cases := []reportCase{
		{
			name: "nothing reported yet",
			want: reported{Ready: notYetReady, Available: notYetReachable},
		},
		{
			name:   "nothing reported yet keeps what was reported before",
			before: previous,
			want: reported{
				Endpoint: previous.Spec.ControlPlaneEndpoint, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready: notYetReady, Available: notYetReachable,
			},
		},
		{
			name:   "ready at the current generation with both Secrets copied",
			status: lodiav1alpha1.ControlPlaneStatus{Endpoint: apiServer, Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"}, Conditions: []metav1.Condition{ready(2), reachable(2)}},
			copied: true,
			want: reported{
				Endpoint: clusterv1.APIEndpoint{Host: "203.0.113.10", Port: 31443}, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready:     trueVerdict(lodiav1alpha1.ReasonReady, "every readiness condition is True"),
				Available: trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{
			name:   "ready with a Secret not yet copied",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(2), reachable(2)}},
			want: reported{
				Ready:     trueVerdict(lodiav1alpha1.ReasonReady, "every readiness condition is True"),
				Available: trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{
			name:   "ready for an older generation initializes and holds Ready back, but not Available",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(1), reachable(1)}},
			copied: true,
			want: reported{
				Initialized: initialized,
				Ready:       notObserved,
				Available:   trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{
			name:   "a refused edit over a tenant that serves is Progressing's verdict",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{refusedReady(1), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(1)}},
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, "APIServerReady: Refused: " + refusal},
				Available: reached,
			},
		},
		{
			name:   "a refusal at rest is Progressing's verdict on a pass that initializes and copies the endpoint and the version",
			status: lodiav1alpha1.ControlPlaneStatus{Endpoint: apiServer, Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"}, Conditions: []metav1.Condition{refusedReady(2), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(2)}},
			copied: true,
			want: reported{
				Endpoint: clusterv1.APIEndpoint{Host: "203.0.113.10", Port: 31443}, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, "APIServerReady: Refused: " + refusal},
				Available: reached,
			},
		},
		{
			name:   "a failure before any Ready is Progressing's verdict",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(2)}},
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, "APIServerReady: Refused: " + refusal},
				Available: reached,
			},
		},
		{
			name:   "the refusal ended is mirrored",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(2), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonIdle, 2), reachable(2)}},
			want:   reported{Ready: mirroredReady, Available: reached},
		},
		{
			name:   "a failure Progressing reports for an older generation is not taken",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{refusedReady(1), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 1), reachable(1)}},
			want:   reported{Ready: notObserved, Available: reached},
		},
		{
			name:       "a failure Progressing reports for an earlier edit is not taken",
			generation: 3,
			status:     lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{refusedReady(1), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(1)}},
			want:       reported{Ready: notObserved, Available: reached},
		},
		{
			name: "Unsupported over Ready Unknown at the current generation is Progressing's verdict",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionUnknown, lodiav1alpha1.ReasonLatestGenerationNotObserved, "APIServerReady is not reported for generation 2", 2),
				progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonUnsupported, 2),
			}},
			want: reported{Ready: verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonUnsupported, "APIServerReady: Refused: " + refusal}, Available: notYetReachable},
		},
		{
			name:   "Failed over Ready False at an older generation is Progressing's verdict",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{schedulerDown(1), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(1)}},
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, "APIServerReady: Refused: " + refusal},
				Available: reached,
			},
		},
		{
			name:   "a part that does not serve is Lodia's Ready on a pass that copies the endpoint and the version",
			status: lodiav1alpha1.ControlPlaneStatus{Endpoint: apiServer, Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.8"}, Conditions: []metav1.Condition{schedulerDown(2), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(2)}},
			copied: true,
			want: reported{
				Endpoint: clusterv1.APIEndpoint{Host: "203.0.113.10", Port: 31443}, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonSchedulerNotLeading, notLeading},
				Available: reached,
			},
		},
		{
			name:       "an unsupported minor at creation is Progressing's verdict over Ready waiting for the target",
			generation: 1,
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionProgressing, metav1.ConditionFalse, lodiav1alpha1.ReasonUnsupported, "spec.version v1.39.0 is not of a minor Lodia runs: 1.35, 1.36, 1.37, 1.38", 1),
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForTarget, "APIServerReady: status.target names no version, since this Lodia cannot run the one of the spec; also AccessReady (WaitingForAPIServer), AddonsApplied (WaitingForAccess), Reachable (InternalProbeFailed), ControllersLeading (WaitingForAccess)", 1),
				condition(lodiav1alpha1.ConditionReachable, metav1.ConditionFalse, lodiav1alpha1.ReasonInternalProbeFailed, "", 1),
			}},
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonUnsupported, "spec.version v1.39.0 is not of a minor Lodia runs: 1.35, 1.36, 1.37, 1.38"},
				Available: verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonInternalProbeFailed, ""},
			},
		},
		{
			name: "Ready False waiting for an input at the current generation is mirrored while Progressing rolls",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForLoadBalancer, "LoadBalancerReady: the load balancer of Service cp-apiserver reports no address yet; also Reachable (WaitingForEndpoint)", 2),
				condition(lodiav1alpha1.ConditionProgressing, metav1.ConditionTrue, lodiav1alpha1.ReasonRollingOut, "APIServer: 0 of 1 replicas updated", 2),
				condition(lodiav1alpha1.ConditionReachable, metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForEndpoint, "status.endpoint is not published yet", 2),
			}},
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForLoadBalancer, "LoadBalancerReady: the load balancer of Service cp-apiserver reports no address yet; also Reachable (WaitingForEndpoint)"},
				Available: verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForEndpoint, "status.endpoint is not published yet"},
			},
		},
		{
			name:   "Failed under another status than False is not taken",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{refusedReady(1), progressing(metav1.ConditionUnknown, lodiav1alpha1.ReasonFailed, 2), reachable(1)}},
			want:   reported{Ready: notObserved, Available: reached},
		},
		{
			name: "not ready does not initialize",
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, "WaitingForEtcd", "etcd has no quorum", 2),
				condition(lodiav1alpha1.ConditionReachable, metav1.ConditionFalse, lodiav1alpha1.ReasonExternalProbeFailed, "the public endpoint does not answer", 2),
			}},
			copied: true,
			want: reported{
				Ready:     verdict{metav1.ConditionFalse, "WaitingForEtcd", "etcd has no quorum"},
				Available: verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonExternalProbeFailed, "the public endpoint does not answer"},
			},
		},
		{
			name:   "ready turning false does not clear initialized",
			before: previous,
			status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{
				condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, "WaitingForEtcd", "etcd has no quorum", 2),
				reachable(2),
			}},
			copied: true,
			want: reported{
				Endpoint: previous.Spec.ControlPlaneEndpoint, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready:     verdict{metav1.ConditionFalse, "WaitingForEtcd", "etcd has no quorum"},
				Available: trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{
			name:   "the version follows Lodia's once reported",
			before: previous,
			status: lodiav1alpha1.ControlPlaneStatus{Kubernetes: &lodiav1alpha1.KubernetesStatus{Version: "v1.35.9"}, Conditions: []metav1.Condition{ready(2), reachable(2)}},
			copied: true,
			want: reported{
				Endpoint: previous.Spec.ControlPlaneEndpoint, Initialized: initialized, Version: "v1.35.9", Versions: []string{"v1.35.9"},
				Ready:     trueVerdict(lodiav1alpha1.ReasonReady, "every readiness condition is True"),
				Available: trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{
			name:   "an empty version is not a report",
			before: previous,
			status: lodiav1alpha1.ControlPlaneStatus{Kubernetes: &lodiav1alpha1.KubernetesStatus{}, Conditions: []metav1.Condition{ready(2), reachable(2)}},
			copied: true,
			want: reported{
				Endpoint: previous.Spec.ControlPlaneEndpoint, Initialized: initialized, Version: "v1.35.8", Versions: []string{"v1.35.8"},
				Ready:     trueVerdict(lodiav1alpha1.ReasonReady, "every readiness condition is True"),
				Available: trueVerdict(lodiav1alpha1.ReasonReachable, "the public endpoint answers /readyz"),
			},
		},
		{name: "the Cluster names the address of the API", cluster: answering, status: serving, copied: true, want: over(answering, initialized, mirroredReady)},
		{name: "the Cluster names another host", cluster: another, status: serving, copied: true, want: over(answering, initialized, anotherHost)},
		{
			name:    "the Cluster names another port",
			cluster: clusterv1.APIEndpoint{Host: answering.Host, Port: 6443}, status: serving, copied: true,
			want: over(answering, initialized, mismatch("203.0.113.10:6443", "203.0.113.10:31443")),
		},
		{
			name:    "an IPv6 address stands in brackets",
			cluster: clusterv1.APIEndpoint{Host: "2001:db8::2", Port: 443}, status: at(ipv6, ready(2), reachable(2)), copied: true,
			want: over(ipv6, initialized, mismatch("[2001:db8::2]:443", "[2001:db8::1]:443")),
		},
		{
			name:    "the IPv6 address of the API written out is that address",
			cluster: clusterv1.APIEndpoint{Host: "2001:0DB8:0:0:0:0:0:1", Port: 443}, status: at(ipv6, ready(2), reachable(2)), copied: true,
			want: over(ipv6, initialized, mirroredReady),
		},
		{
			name:    "the name of the API in other letters and with a dot at its end is that name",
			cluster: clusterv1.APIEndpoint{Host: "API.Example.com.", Port: 443}, status: at(byName, ready(2), reachable(2)), copied: true,
			want: over(byName, initialized, mirroredReady),
		},
		{
			name:    "another name than the API's",
			cluster: byName, status: at(otherName, ready(2), reachable(2)), copied: true,
			want: over(otherName, initialized, mismatch("api.example.com:443", "api.other.example.com:443")),
		},
		{name: "the Cluster has a host without a port", cluster: clusterv1.APIEndpoint{Host: another.Host}, status: serving, copied: true, want: over(answering, initialized, mirroredReady)},
		{
			name:    "Lodia has no endpoint yet, though the owner wrote one into the LodiaControlPlane",
			before:  &v1alpha1.LodiaControlPlane{Spec: v1alpha1.LodiaControlPlaneSpec{ControlPlaneEndpoint: answering}},
			cluster: another, status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(2), reachable(2)}}, copied: true,
			want: reported{Endpoint: answering, Initialized: initialized, Ready: mirroredReady, Available: reached},
		},
		{
			name:    "a name of certSANs, in other letters and on another port, is the owner's own",
			cluster: clusterv1.APIEndpoint{Host: "API.Alpha.example.com", Port: 6443}, certSANs: alpha, status: serving, copied: true,
			want: over(answering, initialized, mirroredReady),
		},
		{
			name:    "the name of the API on another port is wrong, though certSANs has that name, too",
			cluster: clusterv1.APIEndpoint{Host: byName.Host, Port: 6443}, certSANs: []lodiav1alpha1.Hostname{"api.example.com"}, status: at(byName, ready(2), reachable(2)), copied: true,
			want: over(byName, initialized, mismatch("api.example.com:6443", "api.example.com:443")),
		},
		{name: "a host that certSANs does not name", cluster: another, certSANs: alpha, status: serving, copied: true, want: over(answering, initialized, anotherHost)},
		{
			name:    "a part that does not serve comes before another host",
			cluster: another, status: at(answering, schedulerDown(2), reachable(2)), copied: true,
			want: over(answering, nil, verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonSchedulerNotLeading, notLeading}),
		},
		{
			name:    "another host comes before what the owner has to fix",
			cluster: another, status: at(answering, ready(2), progressing(metav1.ConditionFalse, lodiav1alpha1.ReasonFailed, 2), reachable(2)), copied: true,
			want: over(answering, initialized, anotherHost),
		},
		{
			name:    "another host comes before what Lodia waits for",
			cluster: another, status: at(answering, condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, lodiav1alpha1.ReasonWaitingForLoadBalancer, "no address yet", 2), reachable(2)), copied: true,
			want: over(answering, nil, anotherHost),
		},
		{
			name:    "another host comes before a Ready of an older generation",
			cluster: another, status: at(answering, ready(1), reachable(1)), copied: true,
			want: over(answering, initialized, anotherHost),
		},
		{name: "another host is said before Lodia reports Ready", cluster: another, status: at(answering, reachable(2)), copied: true, want: over(answering, nil, anotherHost)},
	}
	for _, reason := range []string{lodiav1alpha1.ReasonUnsupported, lodiav1alpha1.ReasonFailed, lodiav1alpha1.ReasonMaintenanceFailed, lodiav1alpha1.ReasonTimeZoneUnsupported} {
		named := verdict{metav1.ConditionFalse, reason, "APIServerReady: Refused: " + refusal}
		cases = append(cases,
			reportCase{
				name:   reason + " over Ready at the current generation is Progressing's verdict",
				status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(2), progressing(metav1.ConditionFalse, reason, 2), reachable(2)}},
				want:   reported{Ready: named, Available: reached},
			},
			reportCase{
				name:   reason + " over Ready at an older generation is Progressing's verdict",
				status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(1), progressing(metav1.ConditionFalse, reason, 2), reachable(1)}},
				want:   reported{Ready: named, Available: reached},
			},
			reportCase{
				name:   reason + " under Ready False at the current generation is Lodia's Ready",
				status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{schedulerDown(2), progressing(metav1.ConditionFalse, reason, 2), reachable(2)}},
				want:   reported{Ready: verdict{metav1.ConditionFalse, lodiav1alpha1.ReasonSchedulerNotLeading, notLeading}, Available: reached},
			})
		for _, waiting := range []string{
			lodiav1alpha1.ReasonWaitingForTarget, lodiav1alpha1.ReasonWaitingForCertificates, lodiav1alpha1.ReasonWaitingForDatastore, lodiav1alpha1.ReasonWaitingForAPIServer,
			lodiav1alpha1.ReasonWaitingForAccess, lodiav1alpha1.ReasonWaitingForEndpoint, lodiav1alpha1.ReasonWaitingForBackup, lodiav1alpha1.ReasonWaitingForLoadBalancer,
		} {
			cases = append(cases, reportCase{
				name: reason + " over Ready False " + waiting + " at the current generation with a target version is Progressing's verdict",
				status: lodiav1alpha1.ControlPlaneStatus{Target: &lodiav1alpha1.Target{Version: "v1.35.8"}, Conditions: []metav1.Condition{
					condition(lodiav1alpha1.ConditionReady, metav1.ConditionFalse, waiting, "an input is awaited", 2),
					progressing(metav1.ConditionFalse, reason, 2),
					reachable(2),
				}},
				want: reported{Ready: named, Available: reached},
			})
		}
	}
	for _, reason := range []string{
		lodiav1alpha1.ReasonPaused,
		lodiav1alpha1.ReasonWaitingForDatastore, lodiav1alpha1.ReasonWaitingForNodes, lodiav1alpha1.ReasonControllerManagerHeld,
		lodiav1alpha1.ReasonWaitingForWindow, lodiav1alpha1.ReasonSchedulerNotLeading, lodiav1alpha1.ReasonWaitingForReady, lodiav1alpha1.ReasonProgressDeadlineExceeded, lodiav1alpha1.ReasonFleetLimit,
		lodiav1alpha1.ReasonIdle,
	} {
		cases = append(cases,
			reportCase{
				name:   reason + " over Ready at the current generation is not taken",
				status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(2), progressing(metav1.ConditionFalse, reason, 2), reachable(2)}},
				want:   reported{Ready: mirroredReady, Available: reached},
			},
			reportCase{
				name:   reason + " over Ready at an older generation is not taken",
				status: lodiav1alpha1.ControlPlaneStatus{Conditions: []metav1.Condition{ready(1), progressing(metav1.ConditionFalse, reason, 2), reachable(1)}},
				want:   reported{Ready: notObserved, Available: reached},
			})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lcp := &v1alpha1.LodiaControlPlane{}
			if c.before != nil {
				lcp = c.before.DeepCopy()
			}
			if c.certSANs != nil {
				lcp.Spec.APIServer = &lodiav1alpha1.APIServer{CertSANs: c.certSANs}
			}
			object := metav1.ObjectMeta{Name: "cp", Generation: 2}
			if c.generation != 0 {
				object.Generation = c.generation
			}
			content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&lodiav1alpha1.ControlPlane{
				ObjectMeta: object,
				Status:     c.status,
			})
			if err != nil {
				t.Fatal(err)
			}
			cluster := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "demo"}, Spec: clusterv1.ClusterSpec{ControlPlaneEndpoint: c.cluster}}
			if err := report(cluster, lcp, &unstructured.Unstructured{Object: content}, c.copied); err != nil {
				t.Fatal(err)
			}
			got := reportedBy(lcp)
			if c.want.Ready.Message == "" {
				got.Ready.Message = ""
			}
			if c.want.Available.Message == "" {
				got.Available.Message = ""
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("reported (-want +got):\n%s", diff)
			}
		})
	}
}

func rollingOutOver(t *testing.T, lcp *v1alpha1.LodiaControlPlane, progressing ...metav1.Condition) *metav1.Condition {
	t.Helper()
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&lodiav1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Name: "cp", Generation: 2},
		Status: lodiav1alpha1.ControlPlaneStatus{Conditions: append(progressing, metav1.Condition{
			Type: lodiav1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: lodiav1alpha1.ReasonSchedulerNotLeading, ObservedGeneration: 2,
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := report(&clusterv1.Cluster{}, lcp, &unstructured.Unstructured{Object: content}, true); err != nil {
		t.Fatal(err)
	}
	c := conditions.Get(lcp, clusterv1.RollingOutCondition)
	if c == nil {
		t.Fatal("no RollingOut")
	}
	return c
}

func TestRollingOutSaysWhatProgressingSaysAndIsTrueForAChangeThatStopped(t *testing.T) {
	const message = "what Lodia says of the change"
	for _, c := range []struct {
		reason       string
		status, want metav1.ConditionStatus
	}{
		{lodiav1alpha1.ReasonLatestGenerationNotObserved, metav1.ConditionTrue, metav1.ConditionTrue},
		{lodiav1alpha1.ReasonRollingOut, metav1.ConditionTrue, metav1.ConditionTrue},
		{lodiav1alpha1.ReasonUpgrading, metav1.ConditionTrue, metav1.ConditionTrue},
		{lodiav1alpha1.ReasonMaintaining, metav1.ConditionTrue, metav1.ConditionTrue},

		{lodiav1alpha1.ReasonFailed, metav1.ConditionFalse, metav1.ConditionTrue},
		{lodiav1alpha1.ReasonMaintenanceFailed, metav1.ConditionFalse, metav1.ConditionTrue},

		{lodiav1alpha1.ReasonIdle, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonWaitingForWindow, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonFleetLimit, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonWaitingForReady, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonSchedulerNotLeading, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonBackupFailed, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonProgressDeadlineExceeded, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonWaitingForDatastore, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonWaitingForNodes, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonControllerManagerHeld, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonUnsupported, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonTimeZoneUnsupported, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonPaused, metav1.ConditionFalse, metav1.ConditionFalse},
		{lodiav1alpha1.ReasonDeleting, metav1.ConditionFalse, metav1.ConditionFalse},
	} {
		t.Run(c.reason, func(t *testing.T) {
			got := rollingOutOver(t, &v1alpha1.LodiaControlPlane{}, metav1.Condition{Type: lodiav1alpha1.ConditionProgressing, Status: c.status, Reason: c.reason, Message: message, ObservedGeneration: 1})
			if diff := cmp.Diff(verdict{c.want, c.reason, message}, verdict{got.Status, got.Reason, got.Message}); diff != "" {
				t.Errorf("RollingOut (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("nothing yet", func(t *testing.T) {
		got := rollingOutOver(t, &v1alpha1.LodiaControlPlane{})
		want := verdict{metav1.ConditionUnknown, conditions.NotYetReportedReason, "waiting for Lodia to report Progressing of ControlPlane cp"}
		if diff := cmp.Diff(want, verdict{got.Status, got.Reason, got.Message}); diff != "" {
			t.Errorf("RollingOut (-want +got):\n%s", diff)
		}
	})
}

func TestRollingOutTurnsWithTheChangeWhereProgressingStaysFalse(t *testing.T) {
	lastYear := metav1.NewTime(time.Now().AddDate(-1, 0, 0))
	for _, c := range []struct {
		name, reason string
		was, turned  metav1.ConditionStatus
	}{
		{"an edit that Lodia refuses after a time at rest", lodiav1alpha1.ReasonFailed, metav1.ConditionFalse, metav1.ConditionTrue},
		{"the refused edit taken back", lodiav1alpha1.ReasonIdle, metav1.ConditionTrue, metav1.ConditionFalse},
	} {
		t.Run(c.name, func(t *testing.T) {
			lcp := &v1alpha1.LodiaControlPlane{}
			conditions.Set(lcp, metav1.Condition{Type: clusterv1.RollingOutCondition, Status: c.was, Reason: "Before", LastTransitionTime: lastYear})
			got := rollingOutOver(t, lcp, metav1.Condition{Type: lodiav1alpha1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: c.reason, ObservedGeneration: 1, LastTransitionTime: lastYear})
			if got.Status != c.turned || time.Since(got.LastTransitionTime.Time) > time.Hour {
				t.Errorf("RollingOut is %s since %s, want %s since now", got.Status, got.LastTransitionTime, c.turned)
			}
		})
	}
}

func TestAWriteErrorIsReportedOnlyWhenRetryingCannotHelpUntilSomethingChanges(t *testing.T) {
	elsewhere := &controlledElsewhereError{object: named("Secret", "alpha-ca")}
	resource := schema.GroupResource{Group: "lodia.io", Resource: "controlplanes"}
	invalid := apierrors.NewInvalid(schema.GroupKind{Group: "lodia.io", Kind: "ControlPlane"}, "alpha", nil)
	forbidden := apierrors.NewForbidden(resource, "alpha", errors.New("the namespace is terminating"))
	internal := apierrors.NewInternalError(errors.New("etcdserver: leader changed"))
	const denial = `admission webhook "policies.example.com" denied the request: no public load balancers`
	const listed = `admission webhook "policies.example.com" denied the request: ControlPlane.lodia.io "alpha" is invalid: [spec.version: too old, spec.endpoint: public]`
	write := func(kind, name string, err error) error { return &applyError{kind: kind, name: name, err: err} }
	for _, c := range []struct {
		name    string
		errs    []error
		reason  string
		message string
	}{
		{"no error", []error{nil}, "", ""},
		{"an object controlled elsewhere", []error{elsewhere}, v1alpha1.ObjectsControlledElsewhereReason, elsewhere.Error()},
		{"an object controlled elsewhere beside another error", []error{errors.New("first"), elsewhere}, v1alpha1.ObjectsControlledElsewhereReason, elsewhere.Error()},
		{"an object controlled elsewhere before a refusal", []error{elsewhere, forbidden}, v1alpha1.ObjectsControlledElsewhereReason, elsewhere.Error() + "; " + forbidden.Error()},
		{"an object controlled elsewhere after a refusal", []error{forbidden, elsewhere}, v1alpha1.ObjectsControlledElsewhereReason, forbidden.Error() + "; " + elsewhere.Error()},
		{"an invalid object", []error{invalid}, v1alpha1.RefusedReason, invalid.Error()},
		{"a forbidden write", []error{forbidden}, v1alpha1.RefusedReason, forbidden.Error()},
		{"a webhook's denial without a code", []error{apierrors.NewBadRequest(denial)}, v1alpha1.RefusedReason, denial},
		{"a webhook's denial of a write", []error{write("ControlPlane", "alpha", apierrors.NewBadRequest(denial))}, v1alpha1.RefusedReason, "the API server refuses ControlPlane alpha: " + denial},
		{"two writes refused", []error{write("Secret", "alpha-kubeconfig", forbidden), write("Secret", "alpha-ca", forbidden)}, v1alpha1.RefusedReason,
			"the API server refuses Secret alpha-kubeconfig: " + forbidden.Error() + "; the API server refuses Secret alpha-ca: " + forbidden.Error()},
		{"a webhook's denial in several lines", []error{apierrors.NewBadRequest(denial + "\n\nowner:\n  no owner\n")}, v1alpha1.RefusedReason, denial + " owner: no owner"},
		{"a webhook's denial that lists fields without causes", []error{apierrors.NewBadRequest(listed)}, v1alpha1.RefusedReason, listed},
		{"a webhook's denial with causes that it does not list", []error{&apierrors.StatusError{ErrStatus: metav1.Status{
			Code: http.StatusUnprocessableEntity, Message: denial, Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{
				{Field: "spec.version", Message: "too old"}, {Field: "spec.endpoint", Message: "public"},
			}},
		}}}, v1alpha1.RefusedReason, denial},
		{"a refusal behind an internal error", []error{internal, forbidden}, v1alpha1.RefusedReason, forbidden.Error()},
		{"a refusal before an internal error", []error{forbidden, internal}, v1alpha1.RefusedReason, forbidden.Error()},
		{"an expired token", []error{apierrors.NewUnauthorized("the token has expired")}, "", ""},
		{"a namespace that is gone", []error{apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "tenants")}, "", ""},
		{"a conflict", []error{apierrors.NewConflict(resource, "alpha", errors.New("the UID changed"))}, "", ""},
		{"too many requests", []error{apierrors.NewTooManyRequests("try again later", 1)}, "", ""},
		{"an unavailable server", []error{apierrors.NewServiceUnavailable("the API server is restarting")}, "", ""},
		{"an internal error", []error{internal}, "", ""},
		{"a write that failed", []error{write("ControlPlane", "alpha", internal)}, "", ""},
		{"a plain error", []error{errors.New("boom")}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			lcp := &v1alpha1.LodiaControlPlane{}
			returned := reportWriteError(lcp, c.errs...)
			for _, err := range c.errs {
				if !errors.Is(returned, err) {
					t.Errorf("returned %v, want %v in it", returned, err)
				}
			}
			got := meta.FindStatusCondition(lcp.Status.Conditions, clusterv1.ReadyCondition)
			switch {
			case c.reason == "" && got != nil:
				t.Errorf("Ready is %+v, want it unset", got)
			case c.reason != "" && got == nil:
				t.Errorf("Ready is unset, want %s", c.reason)
			case c.reason != "" && (got.Status != metav1.ConditionFalse || got.Reason != c.reason || got.Message != c.message):
				t.Errorf("Ready is %s %s %q, want False %s %q", got.Status, got.Reason, got.Message, c.reason, c.message)
			}
		})
	}
}

func TestARefusalOfSeveralFieldsHasOneTextWhateverTheirOrder(t *testing.T) {
	networking := field.NewPath("spec", "networking")
	const mask = "must be a network in CIDR notation with no bits set beyond its prefix length"
	pods := field.Invalid(networking.Child("podCIDRs").Index(0), "192.168.0.1/16", mask)
	services := field.Invalid(networking.Child("serviceCIDRs").Index(0), "10.128.0.1/12", mask)
	const want = `ControlPlane.lodia.io "alpha" is invalid: [spec.networking.podCIDRs[0]: Invalid value: "192.168.0.1/16": ` + mask +
		`, spec.networking.serviceCIDRs[0]: Invalid value: "10.128.0.1/12": ` + mask + `]`
	for _, causes := range []field.ErrorList{{pods, services}, {services, pods}} {
		err := apierrors.NewInvalid(schema.GroupKind{Group: "lodia.io", Kind: "ControlPlane"}, "alpha", causes)
		if got, ok := refusal(err); !ok || got != want {
			t.Errorf("the text of %q is %q (%t), want %q", err, got, ok, want)
		}
	}
}

func named(kind, name string, owners ...metav1.OwnerReference) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetKind(kind)
	u.SetName(name)
	u.SetOwnerReferences(owners)
	return u
}

func TestAnObjectControlledElsewhereIsNamedWithItsController(t *testing.T) {
	for _, c := range []struct {
		name   string
		object *unstructured.Unstructured
		want   string
	}{
		{
			"a controller", named("ControlPlane", "alpha", metav1.OwnerReference{Kind: "ConfigMap", Name: "previous", UID: "abc", Controller: new(true)}),
			"ControlPlane alpha is controlled by ConfigMap previous (UID abc), and the provider leaves it alone",
		},
		{"no controller", named("Secret", "alpha"), "Secret alpha has no controller, and the provider leaves it alone"},
		{
			"an owner that is not a controller", named("Secret", "alpha", metav1.OwnerReference{Kind: "ConfigMap", Name: "bystander", UID: "def"}),
			"Secret alpha has no controller, and the provider leaves it alone",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := (&controlledElsewhereError{object: c.object}).Error(); got != c.want {
				t.Errorf("message %q, want %q", got, c.want)
			}
		})
	}
}

func TestOnlyAClusterOfTheProvidersKindWakesALodiaControlPlane(t *testing.T) {
	clusterWith := func(group, kind string) *clusterv1.Cluster {
		cluster := &clusterv1.Cluster{}
		cluster.Namespace = "tenants"
		cluster.Spec.ControlPlaneRef = clusterv1.ContractVersionedObjectReference{APIGroup: group, Kind: kind, Name: "alpha-cp"}
		return cluster
	}
	for _, c := range []struct {
		name    string
		cluster *clusterv1.Cluster
		want    []reconcile.Request
	}{
		{"a LodiaControlPlane", clusterWith(v1alpha1.GroupVersion.Group, "LodiaControlPlane"), []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: "tenants", Name: "alpha-cp"}}}},
		{"another kind of the group", clusterWith(v1alpha1.GroupVersion.Group, "LodiaControlPlaneTemplate"), nil},
		{"the kind of another group", clusterWith("controlplane.cluster.x-k8s.io", "LodiaControlPlane"), nil},
		{"no control plane", &clusterv1.Cluster{}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if diff := cmp.Diff(c.want, lodiaControlPlaneOf(c.cluster)); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	clusterAPIsIdentity = "system:serviceaccount:kube-system:lodia-cluster-api"
	unanswered          = "unanswered"
)

const lostConnectionShows = 90 * time.Second

func requireIdentity(ctx context.Context, tenant *tenantAccess) error {
	review := &authenticationv1.SelfSubjectReview{}
	if err := tenant.client.Create(ctx, review); err != nil {
		return err
	}
	if got := review.Status.UserInfo.Username; got != clusterAPIsIdentity {
		return fmt.Errorf("the tenant knows the kubeconfig's user as %q, want %s", got, clusterAPIsIdentity)
	}
	return nil
}

func requireReissued(ctx context.Context, k8s client.Reader, key client.ObjectKey, replaced *tenantAccess) (*tenantAccess, error) {
	reissued, err := reopenTenant(ctx, k8s, key)
	if err != nil {
		return nil, err
	}
	if reissued.cfg.BearerToken == replaced.cfg.BearerToken {
		return nil, fmt.Errorf("Secret %s still holds the replaced token", secret.Name(key.Name, secret.Kubeconfig))
	}
	if err := requireIdentity(ctx, reissued); err != nil {
		return nil, err
	}
	switch err := replaced.client.List(ctx, &corev1.NodeList{}, client.Limit(1)); {
	case err == nil:
		return nil, errors.New("the tenant still accepts the replaced token")
	case !apierrors.IsUnauthorized(err):
		return nil, fmt.Errorf("the tenant does not say whether it accepts the replaced token: %w", err)
	}
	return reissued, nil
}

func requireReconnected(ctx context.Context, k8s client.Reader, key client.ObjectKey, refused time.Time) error {
	if since := time.Since(refused); since < lostConnectionShows {
		return fmt.Errorf("the replaced token was refused %s ago, and a connection lost with it shows only after %s", since.Round(time.Second), lostConnectionShows)
	}
	cluster := &clusterv1.Cluster{}
	if err := k8s.Get(ctx, key, cluster); err != nil {
		return err
	}
	if c := meta.FindStatusCondition(cluster.Status.Conditions, clusterv1.ClusterRemoteConnectionProbeCondition); c == nil || c.Status != metav1.ConditionTrue {
		return fmt.Errorf("RemoteConnectionProbe is %+v", c)
	}
	return nil
}

func tenantThatKnows(t *testing.T, users map[string]string) string {
	t.Helper()
	healthy := tenantHandler(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, known := users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		switch {
		case !known:
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		case user == unanswered && strings.HasSuffix(r.URL.Path, "/nodes"):
			http.Error(w, "etcd has no leader", http.StatusInternalServerError)
		case r.URL.Path == "/apis":
			respond(t, w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"authentication.k8s.io","versions":[{"groupVersion":"authentication.k8s.io/v1","version":"v1"}],"preferredVersion":{"groupVersion":"authentication.k8s.io/v1","version":"v1"}}]}`)
		case r.URL.Path == "/apis/authentication.k8s.io/v1":
			respond(t, w, `{"kind":"APIResourceList","groupVersion":"authentication.k8s.io/v1","resources":[{"name":"selfsubjectreviews","kind":"SelfSubjectReview","namespaced":false,"verbs":["create"]}]}`)
		case r.URL.Path == "/apis/authentication.k8s.io/v1/selfsubjectreviews":
			respond(t, w, fmt.Sprintf(`{"kind":"SelfSubjectReview","apiVersion":"authentication.k8s.io/v1","status":{"userInfo":{"username":%q}}}`, user))
		default:
			healthy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestAReissuedTokenIsAnotherOneOfTheSameUserAndTheReplacedOneIsRefused(t *testing.T) {
	key := client.ObjectKey{Namespace: namespace, Name: "c-w"}
	cases := []struct {
		name, copied string
		users        map[string]string
		failure      string
	}{
		{"a new token, and the old one refused", "new", map[string]string{"new": clusterAPIsIdentity}, ""},
		{"a new token, and the old one still accepted", "new", map[string]string{"new": clusterAPIsIdentity, "old": clusterAPIsIdentity}, "still accepts the replaced token"},
		{"a new token, and no word about the old one", "new", map[string]string{"new": clusterAPIsIdentity, "old": unanswered}, "does not say whether it accepts"},
		{"a new token of another user", "new", map[string]string{"new": "kubernetes-admin"}, `knows the kubeconfig's user as "kubernetes-admin"`},
		{"a new token that the tenant does not know", "new", nil, "does not accept the credential"},
		{"the old token still in the copy and accepted", "old", map[string]string{"old": clusterAPIsIdentity}, "still holds the replaced token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := tenantThatKnows(t, c.users)
			holding := func(token string) client.Client {
				return fake.NewClientBuilder().WithScheme(clientScheme).WithObjects(reachedAt(t, key, server, token)...).Build()
			}
			replaced, err := newTenantAccess(t.Context(), holding("old"), key, tenantRequestTimeout)
			requireNoError(t, err)
			reissued, err := requireReissued(t.Context(), holding(c.copied), key, replaced)
			requireFailure(t, err, c.failure)
			if err == nil && reissued.cfg.BearerToken != "new" {
				t.Errorf("the tenant is opened with the token %q", reissued.cfg.BearerToken)
			}
		})
	}
}

func TestClusterAPIIsReconnectedWhenItsProbeIsTrueLongEnoughAfterTheOldTokenWasRefused(t *testing.T) {
	key := client.ObjectKey{Namespace: namespace, Name: "c-w"}
	long := 2 * lostConnectionShows
	cases := []struct {
		name    string
		refused time.Duration
		status  metav1.ConditionStatus
		failure string
	}{
		{"True long after", long, metav1.ConditionTrue, ""},
		{"True, which may be of before", lostConnectionShows / 2, metav1.ConditionTrue, "shows only after"},
		{"False long after", long, metav1.ConditionFalse, "RemoteConnectionProbe is"},
		{"not reported", long, "", "RemoteConnectionProbe is nil"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cluster := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}
			if c.status != "" {
				cluster.Status.Conditions = []metav1.Condition{{Type: clusterv1.ClusterRemoteConnectionProbeCondition, Status: c.status}}
			}
			k8s := fake.NewClientBuilder().WithScheme(clientScheme).WithObjects(cluster).Build()
			requireFailure(t, requireReconnected(t.Context(), k8s, key, time.Now().Add(-c.refused)), c.failure)
		})
	}
}

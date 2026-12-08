// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/cluster-api/util/secret"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/e2e-framework/klient/k8s/resources"

	"go.lodia.io/cluster-api-provider-lodia/test/clusterctlproxy"
)

type tenantAccess struct {
	cfg       *rest.Config
	client    client.Client
	resources *resources.Resources
}

func tenantRESTConfig(ctx context.Context, k8s client.Reader, key client.ObjectKey, timeout time.Duration) (*rest.Config, error) {
	kubeconfig := &corev1.Secret{}
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: secret.Name(key.Name, secret.Kubeconfig)}, kubeconfig); err != nil {
		return nil, err
	}
	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig.Data[secret.KubeconfigDataName])
	if err != nil {
		return nil, err
	}
	cfg.Timeout = timeout
	cfg.QPS = clusterctlproxy.NoRateLimit
	return cfg, nil
}

func newTenantAccess(ctx context.Context, k8s client.Reader, key client.ObjectKey, timeout time.Duration) (*tenantAccess, error) {
	cfg, err := tenantRESTConfig(ctx, k8s, key, timeout)
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		return nil, err
	}
	r, err := resources.New(cfg)
	if err != nil {
		return nil, err
	}
	return &tenantAccess{cfg: cfg, client: c, resources: r}, nil
}

func openTenant(ctx context.Context, t *testing.T, k8s client.Client, key client.ObjectKey, timeout time.Duration) *tenantAccess {
	t.Helper()
	tenant, err := newTenantAccess(ctx, k8s, key, timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the tenant's API server %s is reached through %s", tenant.cfg.Host, secret.Name(key.Name, secret.Kubeconfig))
	return tenant
}

// Cluster API reads <cluster>-kubeconfig only when its ClusterCache connects
// and keeps the connection until its own credential is refused, so a Secret
// rewritten after the first join reaches the drain and the Node's deletion
// only on a reconnect. Opening the tenant again is what reads the Secret as the
// provider holds it now, and the read proves that its credential authenticates.
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controllers/clustercache/cluster_cache.go#L501-L512
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controllers/clustercache/cluster_accessor.go#L331-L346
func reopenTenant(ctx context.Context, k8s client.Reader, key client.ObjectKey) (*tenantAccess, error) {
	tenant, err := newTenantAccess(ctx, k8s, key, tenantRequestTimeout)
	if err != nil {
		return nil, err
	}
	if err := tenant.client.List(ctx, &corev1.NodeList{}, client.Limit(1)); err != nil {
		return nil, fmt.Errorf("the tenant does not accept the credential of Secret %s: %w", secret.Name(key.Name, secret.Kubeconfig), err)
	}
	return tenant, nil
}

func tenantThatNeverCompletesTLS(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return "https://" + ln.Addr().String()
}

func gatedTenant(t *testing.T, gate func(path string) (delay time.Duration, answers bool)) string {
	t.Helper()
	healthy := tenantHandler(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delay, answers := gate(r.URL.Path)
		if !answers {
			<-r.Context().Done()
			return
		}
		select {
		case <-time.After(delay):
			healthy.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server.URL
}

func tenantThatNeverAnswers(t *testing.T) string {
	t.Helper()
	return gatedTenant(t, func(string) (time.Duration, bool) { return 0, false })
}

func tenantThatNeverAnswersApis(t *testing.T) string {
	t.Helper()
	return gatedTenant(t, func(path string) (time.Duration, bool) { return 0, path == "/api" })
}

var stalledTenants = map[string]func(*testing.T) string{
	"a tenant that accepts connections and never completes TLS": tenantThatNeverCompletesTLS,
	"a tenant that completes TLS and never answers":             tenantThatNeverAnswers,
	"a tenant that answers /api and never /apis":                tenantThatNeverAnswersApis,
}

func isDiscovery(path string) bool {
	return slices.Contains([]string{"/api", "/apis", "/api/v1", "/apis/apps/v1"}, path)
}

func returnsWithin(t *testing.T, limit time.Duration, what string, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("%s is still running after %s", what, limit)
		return nil
	}
}

func tenantThatAccepts(t *testing.T, token string) string {
	t.Helper()
	healthy := tenantHandler(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		healthy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestTheTenantIsOpenedAgainFromTheSecretAsTheProviderHoldsItNow(t *testing.T) {
	key := client.ObjectKey{Namespace: namespace, Name: "c-w"}
	name := secret.Name(key.Name, secret.Kubeconfig)
	listNodes := func(tenant *tenantAccess) error { return tenant.client.List(t.Context(), &corev1.NodeList{}) }
	kubeconfigOf := func(server, token string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name},
			Data:       map[string][]byte{secret.KubeconfigDataName: kubeconfigWithToken(t, server, "tenant", token)},
		}
	}

	t.Run("a Secret whose credential the server accepts", func(t *testing.T) {
		server := tenantThatAccepts(t, "good")
		tenant, err := reopenTenant(t.Context(), fake.NewClientBuilder().WithObjects(kubeconfigOf(server, "good")).Build(), key)
		if err != nil {
			t.Fatal(err)
		}
		if err := listNodes(tenant); err != nil {
			t.Errorf("the tenant that was opened again does not answer: %v", err)
		}
	})

	t.Run("a Secret rewritten with a credential the server refuses, after a tenant was opened from it", func(t *testing.T) {
		server := tenantThatAccepts(t, "good")
		k8s := fake.NewClientBuilder().WithObjects(kubeconfigOf(server, "good")).Build()
		before, err := reopenTenant(t.Context(), k8s, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := k8s.Update(t.Context(), kubeconfigOf(server, "revoked")); err != nil {
			t.Fatal(err)
		}
		if err := listNodes(before); err != nil {
			t.Fatalf("the tenant that was opened before the rewrite should keep its credential: %v", err)
		}
		_, err = reopenTenant(t.Context(), k8s, key)
		if !apierrors.IsUnauthorized(err) || !strings.Contains(err.Error(), name) {
			t.Fatalf("want an Unauthorized error that names Secret %s, got %v", name, err)
		}
	})

	t.Run("a Secret rewritten from a credential the server refuses to one it accepts", func(t *testing.T) {
		server := tenantThatAccepts(t, "second")
		k8s := fake.NewClientBuilder().WithObjects(kubeconfigOf(server, "first")).Build()
		if _, err := reopenTenant(t.Context(), k8s, key); err == nil {
			t.Fatal("the credential that the server refuses was accepted")
		}
		if err := k8s.Update(t.Context(), kubeconfigOf(server, "second")); err != nil {
			t.Fatal(err)
		}
		if _, err := reopenTenant(t.Context(), k8s, key); err != nil {
			t.Fatalf("the rewritten Secret was not read again: %v", err)
		}
	})

	t.Run("no Secret", func(t *testing.T) {
		if _, err := reopenTenant(t.Context(), fake.NewClientBuilder().Build(), key); !apierrors.IsNotFound(err) {
			t.Fatalf("want a NotFound, got %v", err)
		}
	})
}

func TestEveryCallToATenantThatDoesNotAnswerFails(t *testing.T) {
	const timeout = 250 * time.Millisecond
	key := client.ObjectKey{Namespace: namespace, Name: "c-w"}
	for name, stalled := range stalledTenants {
		t.Run(name, func(t *testing.T) {
			url := stalled(t)
			k8s := fake.NewClientBuilder().WithObjects(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: secret.Name(key.Name, secret.Kubeconfig)},
				Data:       map[string][]byte{secret.KubeconfigDataName: serverKubeconfig(t, url, "tenant")},
			}).Build()
			tenant := openTenant(t.Context(), t, k8s, key, timeout)
			if tenant.cfg.Timeout != timeout {
				t.Fatalf("the tenant's rest config has the timeout %s, want %s", tenant.cfg.Timeout, timeout)
			}
			for what, call := range map[string]func() error{
				"the client": func() error { return tenant.client.Get(t.Context(), client.ObjectKey{Name: "n"}, &corev1.Node{}) },
				"resources":  func() error { return tenant.resources.Get(t.Context(), "n", "", &corev1.Node{}) },
				"clientset": func() error {
					_, err := kubernetes.NewForConfigOrDie(tenant.cfg).CoreV1().Pods(metav1.NamespaceDefault).Get(t.Context(), "web", metav1.GetOptions{})
					return err
				},
			} {
				if err := returnsWithin(t, 3*time.Second, what, call); err == nil {
					t.Errorf("%s got an answer", what)
				}
			}
		})
	}
}

type request struct{ path, timeout string }

func recordedServer(t *testing.T, healthy http.Handler) (string, func() []request) {
	t.Helper()
	var (
		mu    sync.Mutex
		asked []request
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, request{r.URL.Path, r.URL.Query().Get("timeout")})
		mu.Unlock()
		healthy.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server.URL, func() []request {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

func requireRequestTimeout(t *testing.T, requests []request, suffix string, want time.Duration) {
	t.Helper()
	var n int
	for _, r := range requests {
		if !strings.HasSuffix(r.path, suffix) {
			continue
		}
		n++
		if r.timeout != want.String() {
			t.Errorf("%s was sent with the timeout %q, want %q", r.path, r.timeout, want)
		}
	}
	if n == 0 {
		t.Errorf("no request was sent to a path ending in %s: %v", suffix, requests)
	}
}

func TestTheDumpWritesTheLogsOfEveryManager(t *testing.T) {
	useDocker(t, fakeDocker)
	url, _ := recordedServer(t, managementHandler(t))
	dir := t.TempDir()
	err := dumpCluster(t.Context(), configFor(t, url), dir)
	want := make(map[string]string)
	for _, ns := range managers {
		log := "log of /api/v1/namespaces/" + ns + "/pods/p/log?"
		want[filepath.Join(ns, "p-c.log")] = log + "container=c"
		want[filepath.Join(ns, "p-c.previous.log")] = log + "container=c&previous=true"
		want[filepath.Join(ns, "p-c2.log")] = log + "container=c2"
		want[filepath.Join(ns, "q-e.log")] = "log of /api/v1/namespaces/" + ns + "/pods/q/log?container=e"
	}
	requireOnlyFiles(t, filepath.Join(dir, "logs"), want)
	if err == nil || strings.Count(err.Error(), "(get pods q)") != len(managers) {
		t.Errorf("the dump's error does not name the failed log of the Pod q once in each of the %d namespaces: %v", len(managers), err)
	}
}

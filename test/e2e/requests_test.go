// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
)

// The metric has no label for the resource, so the requests are told apart by their method alone.
type requestCounts map[string]float64

var requestsTotal = regexp.MustCompile(`(?m)^rest_client_requests_total\{[^}]*method="([A-Z]+)"[^}]*\} (\S+)$`)

func parseRequests(metrics []byte) (requestCounts, error) {
	counts := requestCounts{}
	for _, m := range requestsTotal.FindAllSubmatch(metrics, -1) {
		n, err := strconv.ParseFloat(string(m[2]), 64)
		if err != nil {
			return nil, fmt.Errorf("rest_client_requests_total: %w", err)
		}
		counts[string(m[1])] += n
	}
	if len(counts) == 0 {
		return nil, fmt.Errorf("the metrics hold no rest_client_requests_total")
	}
	return counts, nil
}

func (c requestCounts) since(before requestCounts) requestCounts {
	delta := requestCounts{}
	for method, n := range c {
		delta[method] = n - before[method]
	}
	return delta
}

func (c requestCounts) total() float64 {
	var sum float64
	for _, n := range c {
		sum += n
	}
	return sum
}

func (c requestCounts) String() string {
	var methods []string
	for _, method := range slices.Sorted(maps.Keys(c)) {
		methods = append(methods, fmt.Sprintf("%s %.0f", method, c[method]))
	}
	return fmt.Sprintf("%.0f requests (%s)", c.total(), strings.Join(methods, ", "))
}

// The suite installs the manager with its metrics served without TLS, since a request through the API server's proxy carries no token.
func providerRequests(ctx context.Context, cfg *envconf.Config) (requestCounts, error) {
	bounded, cancel := within(ctx, clientRequestTimeout)
	defer cancel()
	k8s, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	pods := &corev1.PodList{}
	if err := k8s.List(bounded, pods, client.InNamespace(providerNamespace), client.MatchingLabels{"control-plane": "controller-manager"}); err != nil {
		return nil, fmt.Errorf("list the provider's pods: %w", endedBy(bounded, err))
	}
	if len(pods.Items) != 1 {
		return nil, fmt.Errorf("%d pods of the provider's manager, want 1", len(pods.Items))
	}
	clientset, err := kubernetes.NewForConfig(cfg.Client().RESTConfig())
	if err != nil {
		return nil, err
	}
	raw, err := clientset.CoreV1().Pods(providerNamespace).ProxyGet("http", pods.Items[0].Name, "8443", "metrics", nil).DoRaw(bounded)
	if err != nil {
		return nil, fmt.Errorf("read the provider's metrics: %w", endedBy(bounded, err))
	}
	return parseRequests(raw)
}

func TestTheRequestsOfTheProviderAreCountedByMethodAndCodeAndHostAreSummed(t *testing.T) {
	metrics := `# HELP rest_client_requests_total Number of HTTP requests, partitioned by status code, method, and host.
# TYPE rest_client_requests_total counter
rest_client_requests_total{code="200",host="10.96.0.1:443",method="GET"} 120
rest_client_requests_total{code="404",host="10.96.0.1:443",method="GET"} 3
rest_client_requests_total{code="200",host="10.96.0.1:443",method="PATCH"} 40
rest_client_requests_total{code="200",host="10.96.0.1:443",method="PUT"} 1.2e+01
workqueue_adds_total{name="lodiacontrolplane"} 99
`
	counts, err := parseRequests([]byte(metrics))
	if err != nil {
		t.Fatal(err)
	}
	if got := counts.String(); got != "175 requests (GET 123, PATCH 40, PUT 12)" {
		t.Errorf("counts are %s", got)
	}
	later := requestCounts{"GET": 130, "PATCH": 45, "PUT": 14}
	if got := later.since(counts).String(); got != "14 requests (GET 7, PATCH 5, PUT 2)" {
		t.Errorf("the difference is %s", got)
	}
}

func TestMetricsWithoutTheRequestCounterAreAnError(t *testing.T) {
	if _, err := parseRequests([]byte("workqueue_adds_total{name=\"x\"} 1\n")); err == nil {
		t.Error("no error for metrics without the counter")
	}
}

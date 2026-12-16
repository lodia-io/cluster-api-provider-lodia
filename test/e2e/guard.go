// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

// Package e2e is the provider's end-to-end suite, which runs only against a kind cluster named on the command line.
package e2e

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
)

// kind names the context of a cluster kind-<cluster>, and Lodia's own e2e clusters are lodia-e2e-<something>: neither suite takes the other's.
const ContextPrefix = "kind-capl-e2e"

// Whatever the suite starts without the cluster's kubeconfig would otherwise load the current context.
const noKubeconfig = "/nonexistent"

// A name is not enough: the server must be on this host, as kind writes it.
func RequireNamedCluster(path string) error {
	if path == "" {
		return errors.New("E2E_KUBECONFIG is not set: the e2e suite runs only against a cluster named on the command line; make e2e creates one")
	}
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if len(cfg.Contexts) != 1 {
		return fmt.Errorf("%s has %d contexts; the e2e suite needs exactly one", path, len(cfg.Contexts))
	}
	if _, ok := cfg.Contexts[cfg.CurrentContext]; !ok {
		return fmt.Errorf("%s: current context %q does not exist", path, cfg.CurrentContext)
	}
	if !strings.HasPrefix(cfg.CurrentContext, ContextPrefix) {
		return fmt.Errorf("context %q does not start with %q: the e2e suite runs only against its own kind cluster", cfg.CurrentContext, ContextPrefix)
	}
	cluster, ok := cfg.Clusters[cfg.Contexts[cfg.CurrentContext].Cluster]
	if !ok {
		return fmt.Errorf("%s: context %q names a cluster the file does not hold", path, cfg.CurrentContext)
	}
	if server, err := url.Parse(cluster.Server); err != nil || !net.ParseIP(server.Hostname()).IsLoopback() {
		return fmt.Errorf("context %q names the server %q, not a loopback address: the e2e suite runs only against a kind cluster on this host", cfg.CurrentContext, cluster.Server)
	}
	return os.Setenv(clientcmd.RecommendedConfigPathEnvVar, noKubeconfig)
}

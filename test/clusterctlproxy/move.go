// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package clusterctlproxy

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-logr/logr/funcr"
	clusterctlv1 "sigs.k8s.io/cluster-api/cmd/clusterctl/api/v1alpha3"
	clusterctl "sigs.k8s.io/cluster-api/cmd/clusterctl/client"
	logf "sigs.k8s.io/cluster-api/cmd/clusterctl/log"
)

// MoveUntilBlocked returns nil only when Move fails at its wait for the block-move annotation of that object.
// It ends Move as soon as clusterctl logs the wait, which would go on for six minutes.
// The error of an ended context names no object, so the log is the only evidence:
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L376-L378
func MoveUntilBlocked(ctx context.Context, c clusterctl.Client, options clusterctl.MoveOptions, kind, name string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var lines []string
	var blocked atomic.Bool
	// clusterctl's logger is global.
	previous := logf.Log
	defer logf.SetLogger(previous)
	logf.SetLogger(funcr.New(func(prefix, args string) {
		line := prefix + " " + args
		mu.Lock()
		lines = append(lines, line)
		mu.Unlock()
		if blockedOn(line, kind, options.Namespace, name) {
			blocked.Store(true)
			cancel()
		}
	}, funcr.Options{}))

	err := c.Move(ctx, options)
	if err != nil && blocked.Load() && strings.Contains(err.Error(), "error waiting for resources to be ready to move") {
		return nil
	}
	ended := "went through"
	if err != nil {
		ended = "ended with " + err.Error()
	}
	mu.Lock()
	defer mu.Unlock()
	return fmt.Errorf("the move %s, and not at its wait for the block-move annotation of %s %s/%s; clusterctl logged:\n%s", ended, kind, options.Namespace, name, strings.Join(lines, "\n"))
}

// clusterctl logs the kind and the ObjectRef of the object that it waits for:
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L699-L705
// https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L729-L734
func blockedOn(line, kind, namespace, name string) bool {
	return strings.Contains(line, `"msg"="Move blocked by `+clusterctlv1.BlockMoveAnnotation+` annotation`) &&
		strings.Contains(line, ", Kind="+kind+`"`) &&
		strings.Contains(line, fmt.Sprintf(`"resource"={"name"=%q "namespace"=%q}`, name, namespace))
}

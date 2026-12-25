// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import "time"

type suiteBoundSet struct{ Install, Dump time.Duration }

var suiteBounds = suiteBoundSet{Install: 15 * time.Minute, Dump: 2 * time.Minute}

type boundSet struct {
	Apply, Initialized, Endpoint, Kindnet, Running, Ready, Konnectivity, Pod, Available, Move, Unpaused, Deleted time.Duration
	Deployed, Reissued, DeletedAlone, Unconfirmed, HandedOver, TakenOver                                         time.Duration
	ScaleUp, ScaleReady, ScaleAgents, Reconnected, ScaleDown, Rescheduled                                        time.Duration
	Owners, OwnersPaused, OwnersRestored, Finalizers, FinalizersPaused, FinalizersRestored, Settled, Stable      time.Duration
}

// The bound of a step has to fail before go test gives up, since only a step that fails writes the artifacts.
var bounds = boundSet{
	Apply:        time.Minute,
	Initialized:  4 * time.Minute,
	Endpoint:     30 * time.Second,
	Kindnet:      time.Minute,
	Running:      3 * time.Minute,
	Ready:        3 * time.Minute,
	Konnectivity: 2 * time.Minute,
	Pod:          2 * time.Minute,
	Available:    time.Minute,
	Move:         20 * time.Second,
	Unpaused:     30 * time.Second,
	Deployed:     time.Minute,
	Reissued:     2 * time.Minute,
	DeletedAlone: 30 * time.Second,
	Unconfirmed:  30 * time.Second,
	HandedOver:   2 * time.Minute,
	TakenOver:    2 * time.Minute,
	ScaleUp:      3 * time.Minute,
	ScaleReady:   3 * time.Minute,
	ScaleAgents:  2 * time.Minute,
	Reconnected:  3 * time.Minute,
	ScaleDown:    3 * time.Minute,
	Rescheduled:  2 * time.Minute,
	Deleted:      3 * time.Minute,

	Owners:             30 * time.Second,
	OwnersPaused:       30 * time.Second,
	OwnersRestored:     2 * time.Minute,
	Finalizers:         30 * time.Second,
	FinalizersPaused:   30 * time.Second,
	FinalizersRestored: time.Minute,
	Settled:            2 * time.Minute,
	Stable:             2 * time.Minute,
}

const tenantRequestTimeout = 30 * time.Second

const dumpRequestTimeout = 10 * time.Second

// kube-apiserver ends a request that is not long-running after 60 seconds, its default --request-timeout.
// A client that waits longer never cuts short a call that the server would answer, such as a create that waits for webhooks.
var clientRequestTimeout = 75 * time.Second

// controller-runtime's REST mapper discovers without the request's context, so only this ends a discovery.
var discoveryTimeout = 10 * time.Second

const tenantDumpBound = 30 * time.Second

const workerDumpBound = 30 * time.Second

var dockerCallBound = 30 * time.Second

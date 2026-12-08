// Copyright 2026 The Lodia Authors.
// SPDX-License-Identifier: Apache-2.0

package e2e

import "time"

// suiteBounds holds what every job spends on the install and on the dump, which
// no step waits on.
type suiteBoundSet struct{ Install, Dump time.Duration }

var suiteBounds = suiteBoundSet{Install: 15 * time.Minute, Dump: 2 * time.Minute}

type boundSet struct {
	Apply, Initialized, Endpoint, Kindnet, Running, Ready, Konnectivity, Pod, Available, Move, Unpaused, Deleted time.Duration
	Deployed, ScaleUp, ScaleReady, ScaleAgents, ScaleDown, Rescheduled                                           time.Duration
	Owners, OwnersPaused, OwnersRestored, Finalizers, FinalizersPaused, FinalizersRestored, Settled, Stable      time.Duration
}

// bounds holds every wait of the join test. A step's own bound has to fail
// before go test gives up, since only the step's failure writes the artifacts.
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
	ScaleUp:      3 * time.Minute,
	ScaleReady:   3 * time.Minute,
	ScaleAgents:  2 * time.Minute,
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

// kube-apiserver ends a request that is not long-running at its own
// --request-timeout, 60 seconds by default, and ignores a longer timeout query.
// The install's and the steps' client times out every request above that, so
// that it never cuts a call the server would answer, a create that waits for
// webhooks among them.
var clientRequestTimeout = 75 * time.Second

// Controller-runtime's REST mapper discovers without the request's context, so
// only this timeout ends a discovery request.
var discoveryTimeout = 10 * time.Second

const tenantDumpBound = 30 * time.Second

const workerDumpBound = 30 * time.Second

var dockerCallBound = 30 * time.Second

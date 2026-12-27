# The provider confirms the deletion of a ControlPlane only when its Cluster is deleted

Decided 2026-11-23, extended 2026-12-25.

## Decision

- Lodia deletes a `ControlPlane` only with the annotation `lodia.io/deletion-confirmed: "true"`.
  The provider writes it in two cases:
    - while the `Cluster` is being deleted, before it deletes the `ControlPlane`;
    - once the `Cluster` is gone, before it gives up its finalizer and leaves the rest to the garbage collector.
- **A `LodiaControlPlane` that is deleted alone gets no confirmation, and the provider sends no delete without one.**
  It keeps its finalizer, and `Deleting` names the remedies ([the guide](../delete.md#never-delete-a-lodiacontrolplane-alone)).
  Before that [a policy refuses the delete](a-lodiacontrolplane-is-deleted-only-with-its-cluster.md), so this is for one that got past it.
- If such a one was deleted in the foreground, the provider takes the finalizer `foregroundDeletion` off it.
- A `Cluster` is gone once the API server has none of its name.
  The provider asks it past the cache, which lags behind, right before it confirms.
- Without an owner reference to the `Cluster` the provider waits and confirms nothing.
- The confirmation carries the UID that the pass read, so it never reaches a `ControlPlane` that was made since under the same name.

## Why

- Lodia's guard is there for a wrong selector or a GitOps prune ([who-is-trusted](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/decisions/who-is-trusted.md)).
  These hit a `LodiaControlPlane` as easily as a `ControlPlane`, so to confirm every deletion would only move the hole one object up.
- Both guards are admission policies, which somebody can take away, and a `LodiaControlPlane` that was deleted alone may wait for weeks.
  So the provider sends nothing that only a policy would stop.
- While an owner has `foregroundDeletion`, the garbage collector [asks for the delete](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/controller/garbagecollector/garbagecollector.go#L480-L484) of its `ControlPlane` again and again.
  Without it, the owner counts as one that stays.
- Kubernetes says to take a finalizer off only where [its purpose is met in another way](https://github.com/kubernetes/website/blob/bbd9b901035ca6cc8756abc6aa972c1c440b3e49/content/en/docs/concepts/overview/working-with-objects/finalizers.md).
  Here the provider's own finalizer meets it: the `LodiaControlPlane` stays until its `ControlPlane` is gone.
- Deleting the `Cluster` is how a person asks Cluster API to delete its control plane.
- The confirmation has to come before the finalizer goes.
  Lodia refuses the garbage collector, too, and a confirmation that comes later does not wake it: it may [try again](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/controller/garbagecollector/garbagecollector.go#L297-L312) only after [a quarter of an hour](https://github.com/kubernetes/client-go/blob/v0.37.3/util/workqueue/default_rate_limiters.go#L50-L52).
- Cluster API writes the owner reference again on every pass ([cluster_controller_phases.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_phases.go#L51-L66)).
  Until it does, nobody can tell which `Cluster`, if any, asked for the deletion.

## Rejected

- **Confirming every deletion of a `LodiaControlPlane`, or the `ControlPlane` when it is made:** either leaves no guard for any cluster of the provider.
- **Taking a `Cluster` of the same name with another UID for gone:** Cluster API [looks a `Cluster` up by its name alone](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/util/util.go#L160-L190).
  So the cache's lag would decide whether the cluster lives.
- **Letting a `LodiaControlPlane` without an owner reference go:** if its `Cluster` lives, that one loses its control plane object, and the `ControlPlane` its owner.
- **Confirming such a one:** whoever may edit and delete it could delete the cluster and keep the `Cluster`.

## Consequences

- A prune that takes the `Cluster` takes the cluster with it.
- An unconfirmed deletion ends the pass without an error, since trying again changes nothing.
  An event of the `Cluster` or of the `ControlPlane` starts the next pass.
- If a deletion in the foreground gets past the provider's policy, only Lodia's stops the first moment: until the provider's next pass, which a pause of the `Cluster` puts off.
  The credential and the Secrets that the provider made are usually gone by then.
- If the API server has a `Cluster` that the cache does not show, the pass fails, and is tried again until both say the same.
- A `LodiaControlPlane` with neither an owner reference nor a `Cluster` waits for a person.
- Deleting a namespace needs no confirmation, since Lodia lets that pass.

## Code

- `internal/controller/lodiacontrolplane.go` — `reconcileDelete`, `reconcileDeleteWithoutCluster` and `confirm`, held by `deletion_test.go` against Lodia's own admission policies.
- The e2e deletes a `Cluster` under Lodia's chart, which refuses without the confirmation.

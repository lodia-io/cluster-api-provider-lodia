# Deleting says what holds a deletion, in Lodia's words

Decided 2026-12-08.

## Decision

- **`Deleting` of a `LodiaControlPlane` carries the message of Lodia's `Ready`, whole**, with the `ControlPlane` named before it.
  It does so once Lodia's `Ready` has the reason `Deleting`, at any generation.
- What the provider itself waits for, or fails on, has a [reason of its own](../reference/conditions.md#deleting).
- **`Ready`, `Available` and `RollingOut` only point to `Deleting`**, with one message that does not change.
- A message that did not change is not written again.

## Why

- A person deletes a `Cluster` and looks at its `LodiaControlPlane`, while the cause is in Lodia's `ControlPlane`.
  A bucket that refuses to delete the snapshots holds the deletion for as long as it refuses.
- Cluster API [copies `Available` into the `Cluster`](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_status.go#L466-L476).
  If its message followed each step, every step would change the `Cluster` too.
- Lodia's `Ready` names the step in every case.
- Only a deletion writes the reason `Deleting`, so the generation does not matter: an edit of the spec meanwhile would only make the message flap.
  A `Ready` with any other reason is older than the deletion.

## Rejected

- **The message in `Ready` and `Available`, too:** one cause in three places, and a change of the `Cluster` with each step.
- **A time limit, or a shorter message:** a wait that goes on would lose its cause, or the bucket's answer.
- **Lodia's `DatastoreReady` in place of its `Ready`:** it says nothing while the deletion is paused, or once the finalizer is gone.

## Consequences

- The `Cluster` shows that its control plane is being deleted, and not why.
- The pass that removes the last finalizer writes no condition.
  The write would start one more pass, which reads an object that is already gone and fails.
- A condition's message [ends at 32768 characters](https://github.com/kubernetes/apimachinery/blob/v0.37.3/pkg/apis/meta/v1/types.go#L1689-L1694).
  If Lodia's message and the prefix were longer, the write would fail.

## Code

- `internal/controller/lodiacontrolplane.go` — `waitingFor`, `setDeleting`, `completeDeletion` and `reportDeletionError`, held by `deleting_test.go`.

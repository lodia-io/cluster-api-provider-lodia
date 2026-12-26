# A hosted control plane does not move, and a copy of one is never built

Decided 2026-10-26.

## Decision

- **Every `LodiaControlPlane` carries `clusterctl.cluster.x-k8s.io/block-move` for good**, so `clusterctl move` stops before it creates anything.
- **It also records its own UID in `controlplane.lodia.io/uid`.**
  An object whose annotation names another UID is a copy.
  The provider sets `CopyOfAnotherObject` on it and does nothing else, unless it is being deleted.
- Both annotations are written before the `ControlPlane` is made, in one patch that fails if the object has changed since it was read.
- The comparison comes before every other step of a pass, the one that writes `block-move` included.

## Why

- `clusterctl move` makes the objects anew elsewhere and deletes them here.
  The control plane is Lodia's pods, etcd and Secrets in this management cluster, which a move does not carry.
- **`block-move` is not enough.**
  `move --to-directory` with `--from-directory` never reads it ([mover.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go)), and neither does a restore from a backup.
  Both keep the annotations and give the copy a new UID.
- Without the refusal the provider would find no `ControlPlane` for the copy.
  It would make one with a new CA and an empty etcd, and write over both Secrets, without a word.
- `block-move` is never taken away, because the provider could not put it back: a move [pauses the objects first](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L356-L378).

## Rejected

- **A patch that does not check for changes:** the cache may lag behind and hide a UID that the object already carries.
  The patch would then put its own in that place, and the next pass would trust it.

## Consequences

- A refused move takes [about six minutes](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/mover.go#L356-L378), leaves the objects paused and holds back the whole namespace ([what to do](../move.md#after-a-move-that-was-refused)).
- If somebody removes `block-move` by hand, the move fails halfway.
  It has made the copies there and deleted the workers' objects here, when [a policy refuses](a-lodiacontrolplane-is-deleted-only-with-its-cluster.md) the delete of the `LodiaControlPlane`, since a move deletes the `Cluster` after it.
  The `ControlPlane` stays here with its owner, and the copy there is refused.
- A `Cluster` that GitOps makes again from a manifest is not refused: a manifest has no UID annotation.
- Removing the annotation from a copy asks for a new, empty control plane.

## Code

- `internal/controller/lodiacontrolplane.go` — `Reconcile`, `annotate` and `refuseCopy`, held by `guard_test.go` and `move_test.go`.
- Both CRDs carry the label `clusterctl.cluster.x-k8s.io`, so that a move finds them also where clusterctl did not install them.

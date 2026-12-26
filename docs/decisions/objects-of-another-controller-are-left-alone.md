# The provider leaves the objects of others alone, and never makes a lost ControlPlane again

Decided 2026-10-26, extended 2026-12-25.

## Decision

- **A `ControlPlane`, `ComponentCredential`, `<cluster>-kubeconfig` or `<cluster>-ca` that something else controls, or nothing, is not touched.**
  The provider reports `ObjectsControlledElsewhere` and never adopts it.
- **A person hands a running `ControlPlane` over to a new `LodiaControlPlane`**, by its owner reference ([the guide](../delete.md#hand-the-controlplane-over)).
- It copies a Secret of Lodia's only if its own `ControlPlane` controls that Secret.
- **Once a cluster was initialized, a `ControlPlane` that is gone is not made again.**
  The provider reports `ControlPlaneNotFound`.
- All of this is decided on what the API server says, past the cache, before each write: [a pass that has nothing to change sends no request](a-pass-that-changes-nothing-sends-no-request.md).
  The apply carries the UID that was read, so it fails if the `ControlPlane` went in between.

## Why

- A `Cluster` that had another control plane provider still has that one's Secrets under the same names.
  The garbage collector may take a while to delete them.
- The cache may lag behind, and of Secrets it holds only the metadata.
- In a hand-over the owner goes off the `ControlPlane` first.
  An object without an owner is left alone by the [garbage collector](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/controller/garbagecollector/garbagecollector.go#L550-L557) and by the provider, so a person may stop after any step.
- The new `LodiaControlPlane` gets the provider's finalizer before it becomes the owner, so that another delete waits before the provider has seen it.
- It keeps every label and annotation of the old one, since they may be somebody's mark: a ClusterClass [refuses an object without its label](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/topology/cluster/current_state.go#L119-L124).
  Two annotations go: the UID, which would make it [a copy](hosted-control-planes-do-not-move.md), and that of `kubectl apply`.
  `kubectl create` would write the old `resourceVersion` into it, and every later `kubectl apply` would fail.
- It is created and not applied, so one that GitOps has made in the meantime stays as it is.

## Rejected

- **A new `ControlPlane` in place of a lost one:** it would have a new CA and an empty etcd, and the provider would write over both Secrets.
  The cluster would seem to be there while everything in it is gone.
- **Adopting a `ControlPlane` that nobody controls:** it may have been made without Cluster API, and the provider would write its own `spec` over it.

## Consequences

- If somebody removes the owner reference from one of these objects, the provider does not put it back, and the garbage collector will not delete that object.
- A deletion leaves a `ControlPlane` of something else in place.
- After a hand-over the fields of the `LodiaControlPlane` belong to `kubectl`, too, so one that a ClusterClass or Argo CD's server-side apply drops later [stays](https://github.com/kubernetes-sigs/structured-merge-diff/blob/v6.4.2/merge/update.go#L282-L311).

## Code

- `internal/controller/lodiacontrolplane.go` — `current`, `initialized` and `copySecrets`, held by `foreign_test.go`, `credential_test.go`, `races_test.go` and `handover_test.go`.

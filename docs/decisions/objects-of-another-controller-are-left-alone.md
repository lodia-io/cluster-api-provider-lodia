# The provider leaves the objects of others alone, and never makes a lost ControlPlane again

Decided 2026-10-26.

## Decision

- **A `ControlPlane`, `ComponentCredential`, `<cluster>-kubeconfig` or `<cluster>-ca` that something else controls, or nothing, is not touched.**
  The provider reports `ObjectsControlledElsewhere` and never adopts it.
- It copies a Secret of Lodia's only if its own `ControlPlane` controls that Secret.
- **Once a cluster was initialized, a `ControlPlane` that is gone is not made again.**
  The provider reports `ControlPlaneNotFound`.
- All of this is decided on what the API server says, past the cache, before each write: [a pass that has nothing to change sends no request](a-pass-that-changes-nothing-sends-no-request.md).
  The apply carries the UID that was read, so it fails if the `ControlPlane` went in between.

## Why

- A `Cluster` that had another control plane provider still has that one's Secrets under the same names.
  The garbage collector may take a while to delete them.
- The cache may lag behind, and of Secrets it holds only the metadata.

## Rejected

- **A new `ControlPlane` in place of a lost one:** it would have a new CA and an empty etcd, and the provider would write over both Secrets.
  The cluster would seem to be there while everything in it is gone.

## Consequences

- If somebody removes the owner reference from one of these objects, the provider does not put it back, and the garbage collector will not delete that object.
- A deletion leaves a `ControlPlane` of something else in place.

## Code

- `internal/controller/lodiacontrolplane.go` — `current`, `initialized` and `copySecrets`, held by `foreign_test.go`, `credential_test.go` and `races_test.go`.

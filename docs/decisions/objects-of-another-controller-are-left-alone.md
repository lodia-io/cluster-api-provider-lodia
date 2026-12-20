# The provider leaves the objects of others alone, and never makes a lost ControlPlane again

Decided 2026-10-26.

## Decision

- **A `ControlPlane`, `ComponentCredential`, `<cluster>-kubeconfig` or `<cluster>-ca` that something else controls, or nothing, is not touched.**
  The provider reports `ObjectsControlledElsewhere` and never adopts it.
- It copies a Secret of Lodia's only if its own `ControlPlane` controls that Secret.
- **Once a cluster was initialized, a `ControlPlane` that is gone is not made again.**
  The provider reports `ControlPlaneNotFound`.
- All of this is decided on what the API server says, past the cache, with one exception: the source of a copy.
  The apply carries the UID that was read, so it fails if the `ControlPlane` went in between.
- **A source Secret is read past the cache only when its metadata in the cache is not what the last copy was made from.**
  That is the UID of the `ControlPlane` that controls the source, the source's own UID and its resourceVersion.
  A watch keeps the metadata current, and a source that something else controls is never taken for one that was copied.
- **The copy is read past the cache at every pass.**
  It carries the Cluster's label, not Lodia's, so the cache holds no copy and no watch wakes a pass for one.
- **A write that the object already shows as done is not sent.**
  A pass remembers for 30 minutes what each of its writes left.
  It sends no write when the object it has just read still shows that.
  A create, and the pass after a failed write, are never skipped.
  - For a `ControlPlane` and a `ComponentCredential` it is the UID, the generation and a hash of the applied fields.
    The Cluster's label and the provider's owner reference must be on the object as read.
  - For a copy it is the UID and the resourceVersion of the copy, with the identity of the source it was made from.

## Why

- A `Cluster` that had another control plane provider still has that one's Secrets under the same names.
  The garbage collector may take a while to delete them.
- The cache may lag behind, and of Secrets it holds only those with Lodia's label, and only their metadata.
- The metadata of a source in the cache is never of another object, only older than the API server's.
  A renewal of the source reaches the pass through its watch, and the copy is made from it then.
- Lodia writes the status of a `ControlPlane` all the time, so its resourceVersion would never be the one that was remembered.
  The generation changes with the spec alone, which is all that the provider applies besides a label and an owner reference.

## Rejected

- **A new `ControlPlane` in place of a lost one:** it would have a new CA and an empty etcd, and the provider would write over both Secrets.
  The cluster would seem to be there while everything in it is gone.
- **Reading the source from the cache at every pass:** the cache holds only the metadata of a Secret, so its data would still come from the API server.

## Consequences

- A change to a copy, or the deletion of one, is seen at the next pass, which a resync starts at the latest.
- A change to a `ControlPlane` or a `ComponentCredential` that leaves its generation as it was, such as one to the managed fields, is put back after 30 minutes.
- If somebody removes the owner reference from one of these objects, the provider does not put it back, and the garbage collector will not delete that object.
- A deletion leaves a `ControlPlane` of something else in place.

## Code

- `internal/controller/lodiacontrolplane.go` — `current`, `initialized`, `applyOwned` and `copySecret`, held by `foreign_test.go`, `credential_test.go`, `races_test.go` and `requests_test.go`.
- `internal/controller/sent.go` — what a pass remembers.

# A LodiaControlPlane's Deleting condition says what holds its deletion in Lodia's words, and Ready and Available only point to it

Decided 2026-12-08.

## Decision

- `Deleting` is a condition of the `LodiaControlPlane`, as the contract recommends and `KubeadmControlPlane` has it ([conditions][cp-deleting], [the condition][kcp-deleting]), and the provider's patch owns it, as `KubeadmControlPlane`'s owns its own ([owned][kcp-owned]).
  It is `False`, `NotDeleting`, with no message, where the pass starts to write status, which is after the pass that writes the annotations, and on a copy of another object that the provider refuses.
- During the deletion it is `True`, with the reason and message of the state the pass finds:

  | state | reason | message |
  |---|---|---|
  | the `ControlPlane` is being deleted and its `Ready` has the reason `Deleting` | `WaitingForControlPlaneDeletion` | `ControlPlane <namespace>/<name>: ` and the message of that `Ready`, as Lodia wrote it |
  | the delete is sent and Lodia has not reported on it yet | `WaitingForControlPlaneDeletion` | `waiting for ControlPlane <namespace>/<name> to be deleted` |
  | the delete is refused as unconfirmed, the `Cluster` not being deleted | `DeletionNotConfirmed` | the refusal, the remedies and the API server's answer |
  | the API server refuses another read or write of the deletion, with Forbidden or Invalid | `Refused` | the server's answer |
  | the owner reference to the `Cluster` is missing while the provider's finalizer is there | `WaitingForOwnerReference` | that the provider deletes nothing without it, and the remedy ([decision](a-controlplane-is-confirmed-only-for-its-clusters-deletion.md)) |
  | any other error of the deletion | `InternalError` | `Please check controller logs for errors`, as `KubeadmControlPlane` says ([error][kcp-internal]) |
  | the provider's finalizer is gone, with the `ControlPlane` gone, another controller's, or left to the garbage collector once the `Cluster` is gone, and another finalizer keeps the object | `DeletionCompleted` | `Deletion completed`, as `KubeadmControlPlane` says ([completed][kcp-completed]) |

- Lodia's message is copied while its `Ready` has the reason `Deleting`, at whatever generation: only a deletion writes that reason ([Lodia's `Ready`][lo-deleting]), so a spec edit during a deletion does not make the message flap.
  A `Ready` with any other reason was written before the deletion and is never copied.
- The message is copied whole, with no timeout and no truncation, and a message that Lodia leaves unchanged writes nothing.
  The pass comes with the events of the `ControlPlane`, so nothing is requeued for it, and an error is still returned for the backoff.
  Every rule of the finalizer stays as it was.
- `Ready` and `Available` are `False`, `Deleting`, with one message, `the LodiaControlPlane is being deleted: its condition Deleting says what it waits for`, on every pass that writes `Deleting` `True`, those that end in an error included.
- Every pass of the deletion writes them but one that the pause holds, one whose read of the `Cluster` fails, and the one that removes the object's last finalizer.

## Why

- A person who deletes a `Cluster` reads its `LodiaControlPlane`, and what holds the deletion is in Lodia's `ControlPlane`: a store that refuses the delete of the snapshots holds it for as long as it refuses, with the step and the store's answer in the message of Lodia's `Ready` ([Delete a cluster][lo-delete], [what `Ready` says][lo-ref-ready]).
  The provider said only that it waited.
- The cause lives in one place, `Deleting`.
  The `Cluster` mirrors `Available` into its `ControlPlaneAvailable` ([conditions][cp-conditions], [mirror][cs-available]), so an `Available` whose message followed each step would change the `Cluster` with it.
- Lodia's `Ready` already names the step in every case: the finalizer gone and the finalizers that remain, a pause, the step of `DatastoreReady` (the etcd, the snapshots, the claims), and, before Datastore's first pass of the deletion, only that the `ControlPlane` is being deleted ([`deleting`][lo-deleting], [what `Ready` says][lo-ref-ready]).
  Copying `DatastoreReady` would leave the other cases to the provider.
- Lodia's `Ready` is copied with the object named, since the message is another controller's text: Gardener names the kind, the namespace and the name of the extension object whose last error it quotes ([the wait][ga-wait]), and HyperShift copies the control plane's condition onto the `HostedCluster`, its message as it is, while the control plane is being deleted ([the copy][hs-copy]).
- HyperShift writes the copy only when the message changed ([the copy][hs-copy]), so the provider writes nothing for a message that stays.
- `KubeadmControlPlane` writes the other reasons, `InternalError` and `DeletionCompleted`, with those messages ([error][kcp-internal], [completed][kcp-completed]), and its `Deleting` is `False`, `NotDeleting` outside a deletion ([the condition][kcp-deleting]).
- The pass that removes the last finalizer writes no condition, which nobody could read: Cluster API's patch helper sends the conditions before the metadata ([Patch][capi-patch]), and the event of that write starts another pass, which reads the object from the cache after it is gone and fails on it.
- The reason `Deleting` alone decides, and not `observedGeneration`: a `Ready` that says `Deleting` is the deletion's at any generation, while one with another reason is older than the deletion.

## Rejected

- Copying the message into `Ready` and `Available` — each step of the deletion would change the `Cluster`'s `ControlPlaneAvailable`, and the message would live in three places.
- A timeout that stops copying, or truncating the message — Lodia holds the deletion for as long as its store refuses, so a message that stopped changing would hide the cause of a wait that goes on, and one cut short would hide the store's answer.
- Copying Lodia's `DatastoreReady` instead of its `Ready` — it says nothing while the finalizer is gone or the deletion is paused.

## Consequences

- A deletion that Lodia holds shows its step and its cause in `kubectl get lodiacontrolplane -o yaml`, and the `Cluster` shows `Deleting` without them.
- The message is at most a condition's 32768 characters, the prefix included: a `Ready` of Lodia's that brought it past that would fail the write, and the pass would return its error.
- `Ready` and `Available` of a deleting `LodiaControlPlane` no longer carry the remedy of an unconfirmed delete: it is in `Deleting`, `DeletionNotConfirmed` ([a-controlplane-is-confirmed-only-for-its-clusters-deletion](a-controlplane-is-confirmed-only-for-its-clusters-deletion.md)).

## Code

- `internal/controller/lodiacontrolplane.go` — `reconcileDelete`, `reconcileDeleteWithoutCluster`, `completeDeletion`, `waitingFor`, `setDeleting`, `setNotDeleting` and `reportDeletionError`; `ownedConditions` holds `Deleting`.
- `internal/controller/deleting_test.go` — `TestLodiasDeletionMessageIsCopiedWithItsAttributionAndFollowsItAndAnUnchangedOneWritesNothing`, `TestALongMessageOfLodiasArrivesWhole`, `TestAReadyFromBeforeTheDeletionIsNotCopiedAndADeletingOneAtAnOlderGenerationIs`, `TestAnErrorReplacesTheRefusalOfAnUnconfirmedDeleteAndIsReturned`, `TestAnotherFinalizerKeepsTheLodiaControlPlaneWhichSaysTheDeletionCompleted`, `TestAnObjectThatIsNotBeingDeletedSaysSo`, `TestTheManagersPatchOwnsDeletingAndOverwritesAForeignValue`, `TestTheLastPassOfADeletionWritesNoConditions`, `TestThePassThatWritesTheAnnotationsWritesNoStatus`, `TestARefusedConfirmationIsNamedInDeletingAndReturned`, `TestAMissingOwnerReferenceLeavesTheClustersPauseAndHeedsTheAnnotation`, `TestThePatchOnceTheClusterIsGoneOwnsDeletingAndOverwritesAForeignValue` and `TestAnotherFinalizerShowsTheDeletionCompletedWhereTheProviderLeavesTheControlPlane`.
- `internal/controller/deletion_test.go` — the refusal, its two remedies, the missing owner reference, the forbidden delete and the failed ones.

<!-- Cluster API v1.15.0-beta.0 -->
[cp-conditions]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L715-L759
[cp-deleting]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L736-L741
[cs-available]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_status.go#L450-L494
[capi-patch]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/util/patch/patch.go#L169-L182
[kcp-deleting]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/controlplane/kubeadm/reconcilers/kubeadmcontrolplane/status.go#L562-L578
[kcp-owned]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/controlplane/kubeadm/reconcilers/kubeadmcontrolplane/kubeadmcontrolplane_controller.go#L401-L415
[kcp-completed]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/controlplane/kubeadm/reconcilers/kubeadmcontrolplane/kubeadmcontrolplane_controller.go#L759-L760
[kcp-internal]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/controlplane/kubeadm/reconcilers/kubeadmcontrolplane/kubeadmcontrolplane_controller.go#L784-L788

<!-- Gardener v1.155.2 -->
[ga-wait]: https://github.com/gardener/gardener/blob/v1.155.2/pkg/extensions/customresources.go#L235-L250

<!-- HyperShift v0.1.89 -->
[hs-copy]: https://github.com/openshift/hypershift/blob/v0.1.89/hypershift-operator/controllers/hostedcluster/hostedcluster_controller.go#L550-L575

<!-- Lodia at acd22a7, v0.1.0-alpha.3 -->
[lo-deleting]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/decide.go#L157-L174
[lo-delete]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/operations.md?plain=1#L95-L124
[lo-ref-ready]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L152

# Conditions

A `LodiaControlPlane` reports in `status.conditions`, with a reason and a message:

```sh
kubectl -n demo get lodiacontrolplane demo -o jsonpath=\
'{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

Most reasons are Lodia's, word for word: [its page](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/reference/conditions.md) says what each means and what to do.
The tables below hold the others.

While a `LodiaControlPlane` is being deleted, `Available`, `Ready` and `RollingOut` are false with the reason `Deleting`, and `Deleting` says the rest.

## Available

It copies `Reachable` of Lodia's `ControlPlane`: true while the API of the cluster answers, konnectivity too, and behind a Gateway the tunnel.
Cluster API shows it on the `Cluster` as `ControlPlaneAvailable`.

| Reason | What it means, and what to do |
|---|---|
| `NotYetReported` | Lodia has not said anything yet. |
| `ControlPlaneNotFound`, `CopyOfAnotherObject` | See `Ready`. |

## Ready

It is true while the control plane works with all that you asked for.
When something is wrong, it takes the first of these that applies:

1. The API server refuses what the provider writes, or one of its objects belongs to something else: the reasons are below.
2. A part of the control plane does not work: Lodia's `Ready` says which.
3. The `Cluster` has another address than the API, so new nodes cannot join.
4. You have something to fix, such as a version that Lodia does not run: Lodia's `Progressing` says what.
5. Lodia waits for something: its `Ready` says for what.
6. Lodia may not have your last edit yet, or is at work on it.

| Reason | What it means, and what to do |
|---|---|
| `NotYetReported` | Lodia has not said anything yet. If this stays, see that Lodia runs. |
| `LatestGenerationNotObserved` | Lodia is at work on your last edit, or may lack it, since the provider's last write failed and is tried again. The message says which. If the provider goes on failing, the manager's log says why. |
| `Refused` | The API server, or a policy or webhook behind it, refuses [an object that the provider makes](fields.md#what-the-provider-makes). The message names the object and quotes the answer, which says what to mend. If a running cluster cannot take the change, such as [an older minor version](../upgrade-kubernetes.md#if-it-stops) during an upgrade, put the old value back at once. No other edit reaches Lodia until then. Only where no `ControlPlane` was ever made, delete the `Cluster` and create it anew. |
| `ObjectsControlledElsewhere` | One of those objects belongs to something else, or to nobody. The message names it and its owner, and nothing is overwritten. Delete a leftover Secret or `ComponentCredential`, whose owner is gone or that has none, and the provider goes on. Never delete a `ControlPlane` for this: it is a running cluster. If it belongs to an earlier `LodiaControlPlane` of the same name, as when GitOps made yours again, or if a hand-over stopped halfway, [hand it over](../delete.md#hand-the-controlplane-over). If another cluster needs the object, give your `Cluster` another name. |
| `ControlPlaneNotFound` | Lodia's `ControlPlane` of a running cluster [is gone](../move.md#a-controlplane-that-is-gone), and is not made again. |
| `CopyOfAnotherObject` | This object was [moved or restored](../move.md#a-copy-is-refused), and nothing is built for it. |
| `EndpointMismatch` | The message names the address that the `Cluster` has, and the one at which the API answers. New nodes call the first: [set the right one](../troubleshooting.md#new-nodes-call-the-wrong-address). Another name of your own for the API has to stand in `apiServer.certSANs` when you create the cluster. It is then taken as right, whatever its port. |

## RollingOut

It copies `Progressing` of Lodia's `ControlPlane`: true while a change is under way, such as a new version, and the message says how far it is.

- If the change has stopped, it stays true with `Failed` or `MaintenanceFailed`, and the message says why.
- If a change only waits, for its maintenance window or for the nodes, it is false, and the message says for what.
- It is true also while a pod of the control plane is missing, as during a drain, though nothing changes.
- With `Paused`, `Unsupported`, `TimeZoneUnsupported`, `WaitingForDatastore`, `WaitingForNodes` or `ControllerManagerHeld` it is false, and says nothing of another change that is under way.

Cluster API shows it in `RollingOut` of the `Cluster`, together with that of the workers.

| Reason | What it means, and what to do |
|---|---|
| `NotYetReported` | Lodia has not said anything yet. |
| `ControlPlaneNotFound`, `CopyOfAnotherObject` | See `Ready`. |

## Deleting

| Reason | What it means, and what to do |
|---|---|
| `NotDeleting` | It is not being deleted. |
| `WaitingForControlPlaneDeletion` | Lodia is at work, and the message says [at which step](../delete.md#when-the-deletion-hangs). |
| `DeletionNotConfirmed` | The `LodiaControlPlane` was deleted, but [not its `Cluster`](../delete.md#never-delete-a-lodiacontrolplane-alone). The provider's policy refuses that, so it was gone or not in force yet, or the CRD was deleted. The cluster still runs, but Cluster API drains no machine that it removes: pause the `Cluster` now. To keep the cluster, [hand its `ControlPlane` over](../delete.md#hand-the-controlplane-over) to a new `LodiaControlPlane`. To end it, unpause the `Cluster` and delete it. |
| `Refused` | The API server refuses a step of the deletion, and the message quotes it. |
| `WaitingForOwnerReference` | The object does not say which `Cluster` it belongs to. While the `Cluster` exists and is not paused, Cluster API mends that by itself. Without a `Cluster`, [finish the deletion by hand](../delete.md#when-the-deletion-hangs). |
| `InternalError` | Something else failed. The provider tries again by itself, and the manager's log says why. |
| `DeletionCompleted` | The provider is done, and a finalizer of somebody else still holds the object. |

## Paused

True while the `Cluster` has `spec.paused: true`, or the `LodiaControlPlane` has the annotation `cluster.x-k8s.io/paused`.
The provider then changes and deletes nothing, and the other conditions stay as they were.
Lodia goes on with its own work.

To stop Lodia as well, set `spec.paused` on its `ControlPlane`.
The provider leaves that field alone.

## Version and initialization

Two more fields of the status decide whether workers come:

- `status.version` is the oldest Kubernetes version that any part of the control plane runs.
  Until there is one, or while it is behind `spec.version`, Cluster API makes no machine.
- `status.initialization.controlPlaneInitialized` turns true once Lodia was ready and both Secrets are copied, and stays so.
  If it does not although `Ready` is true, [ask Cluster API's credential](../troubleshooting.md#ready-is-true-but-the-cluster-is-not-initialized).

# Move and restore

## A cluster does not move

`clusterctl move` takes the objects of Cluster API to another management cluster and deletes them in the old one.
But the control plane itself, with its etcd, runs in the old one, and would stay behind.
So the provider [refuses](decisions/hosted-control-planes-do-not-move.md): every `LodiaControlPlane` carries the annotation `clusterctl.cluster.x-k8s.io/block-move`.

Never remove that annotation to get a move through: it would fail halfway.
The control plane would stay in the old management cluster, the `Machine`s would be in the new one alone, and the provider there would refuse the copy.

A `Backup` does not take a cluster there either: `restoreFrom` names one in the same namespace.
A cluster that moves is [on Lodia's roadmap](https://github.com/lodia-io/lodia/blob/6f3e243f442a5348d899576a4372ee6a0ff77f6e/docs/roadmap.md).

## After a move that was refused

A move waits about six minutes and fails.
`--dry-run` does not tell you so beforehand: it succeeds.

It leaves every `Cluster` and `ClusterClass` of the namespace paused, so start them again:

```sh
kubectl -n demo patch cluster demo --type merge -p '{"spec":{"paused":false}}'
kubectl -n demo annotate clusterclass standard cluster.x-k8s.io/paused-
```

A move takes a whole namespace.
One hosted cluster in it therefore holds back all the others, too.

## A copy is refused

A copy of a `LodiaControlPlane` comes from `clusterctl move --from-directory`, or from a backup of Cluster API's objects.
The provider builds nothing for it, or it would put an empty cluster in place of yours.
`Ready` and `Available` then say `CopyOfAnotherObject`.

It knows a copy by the annotation `controlplane.lodia.io/uid`, which holds the UID of the first object.

What to do depends on what you want:

- **The cluster as it was:** restore etcd of the management cluster, which keeps the UIDs, and not single objects.
- **A new, empty cluster under that name:** remove the annotation.
  Its CA is a new one, so every old node and kubeconfig is lost:

    ```sh
    kubectl -n demo annotate lodiacontrolplane demo controlplane.lodia.io/uid-
    ```

- **Nothing:** first see whether another cluster runs on the machines that the copied `Machine`s name, as the original does after `move --from-directory`.
    - If none does, delete the copied `Cluster`.
      Cluster API deletes those machines, too.
    - If one does, that would delete its workers.
      Pause the copied `Cluster` at once, and leave it paused, since Cluster API does nothing then.
      Delete it and its objects, and take their finalizers off, those of the `Cluster` last.

A `Cluster` that GitOps creates again from its manifest is no copy, since the manifest does not hold the annotation.

## A ControlPlane that is gone

If somebody deletes Lodia's `ControlPlane` of a running cluster, the provider does not make it again: that would be an empty cluster.
`Ready` says `ControlPlaneNotFound`.
Delete the `Cluster` and create it anew, [from a `Backup`](#start-from-a-backup) if you have one.

## Start from a Backup

Follow [Lodia's guide](https://github.com/lodia-io/lodia/blob/6f3e243f442a5348d899576a4372ee6a0ff77f6e/docs/guides/replace.md), with two differences:

- Make and delete clusters by their `Cluster`, and name the `Backup` in the new `LodiaControlPlane`:

    ```yaml
    spec:
      restoreFrom:
        backupRef: {name: demo-before-migration}
    ```

- Release the new one there, too, but only once the guide says that it is safe:

    ```sh
    kubectl -n demo patch lodiacontrolplane demo-2 --type merge \
      -p '{"spec":{"restoreFrom":{"release":"Released"}}}'
    ```

    If you release Lodia's `ControlPlane` instead, `Ready` says `Refused` until you do the same here.

Cluster API gets its kubeconfig at the release, once the old cluster is gone, and makes the workers after that.

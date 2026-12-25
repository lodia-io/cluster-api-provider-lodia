# Delete a cluster

There is no last snapshot.
If you may want the cluster back, [take a `Backup`](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/backup.md) first.

What the cluster made in a cloud can stay behind: disks, load balancers and DNS records.
A cluster that you [start from its `Backup`](move.md#start-from-a-backup) needs them.
If you do not need them, delete inside the cluster first, while its nodes run: claims with their workloads, Services of type `LoadBalancer`, Ingresses and Gateways.

Then delete the `Cluster`:

```sh
kubectl -n demo delete cluster demo
```

Cluster API deletes the workers, and then the control plane.
Lodia deletes a `ControlPlane` only with a confirmation, and here the provider gives it.

What becomes of etcd's volumes and of the snapshots in the bucket, [the `DatastoreClass` decides](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/delete.md#what-happens-to-the-data).
To keep the snapshots of this one cluster, annotate Lodia's `ControlPlane` before you delete:

```sh
kubectl -n demo annotate controlplane demo lodia.io/keep-snapshots=true
```

## When the deletion hangs

`Deleting` of the `LodiaControlPlane` says what it waits for:

```sh
kubectl -n demo get lodiacontrolplane demo \
  -o jsonpath='{.status.conditions[?(@.type=="Deleting")].message}{"\n"}'
```

- **The bucket refuses to delete the snapshots.**
  Mend its credentials or its permissions, and the deletion goes on within a minute.
  Or set the annotation from above: the snapshots then stay.
- **A pod of etcd is stuck on a lost node.**
  Once the node is really gone, delete the pod with `--grace-period=0 --force`.
- **Something is paused.**
  Neither a paused `Cluster`, a paused `LodiaControlPlane` nor a paused `ControlPlane` is deleted.
  The message names only the last one: for the other two it stays as it was.
- **The `LodiaControlPlane` names no `Cluster`, and there is none any more.**
  To let the control plane go, annotate its `ControlPlane` with `lodia.io/deletion-confirmed=true`.
  Then remove the finalizer `controlplane.lodia.io/lodiacontrolplane` from the `LodiaControlPlane`.

An empty line means that workers are still being deleted, that the `Cluster` or the `LodiaControlPlane` is paused, or that [the provider does not run](troubleshooting.md#there-are-no-conditions).

[Conditions](reference/conditions.md#deleting) lists every reason.

## Never delete a LodiaControlPlane alone

Without its `Cluster` being deleted, the provider leaves the `ControlPlane` alone.
This is so that a wrong selector or a GitOps tool cannot delete a cluster by accident.
The `LodiaControlPlane` then waits with `DeletionNotConfirmed`, and the cluster goes on running.
But Cluster API no longer drains a machine that it removes, and leaves its `Node` behind.
Within a week it also loses its access to the cluster.

So pause the `Cluster` at once, which stops every rollout and every `MachineHealthCheck`:

```sh
kubectl -n demo patch cluster demo --type merge -p '{"spec":{"paused":true}}'
```

A delete cannot be taken back.
You can only finish it, and that deletes the running cluster.
If you need the cluster, first take a `Backup` of its `ControlPlane`, which nothing has deleted yet, and [start a new cluster from it](move.md#start-from-a-backup).

Then set `paused` back to `false`, since nothing is deleted while the `Cluster` is paused, and delete the `Cluster`.

Argo CD [prunes in the foreground by default](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#resources-prune-deletion-propagation-policy), and `--cascade=foreground` does the same.
Kubernetes then deletes what the `LodiaControlPlane` owns until the provider stops that, and for this moment only Lodia's own policy saves the `ControlPlane`.
Cluster API's credential and the Secrets `<cluster>-kubeconfig` and `<cluster>-ca` are usually gone by then.
Nothing writes them again, and no new node can join.
Deleting the `Cluster` still works.

## Deleting a namespace

This deletes the clusters in it without any confirmation, and etcd's volumes with them.
Lodia shows [how to guard it](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/delete.md#delete-a-namespace).

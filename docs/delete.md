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
If a tool deletes the `LodiaControlPlane` at the same time, that may be refused: it goes with the `Cluster` all the same.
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
  The message names only the last one.
- **The `LodiaControlPlane` names no `Cluster`, and there is none any more.**
  To let the control plane go, annotate its `ControlPlane` with `lodia.io/deletion-confirmed=true`.
  Then remove the finalizer `controlplane.lodia.io/lodiacontrolplane` from the `LodiaControlPlane`.

An empty line means that workers are still being deleted, that the `Cluster` or the `LodiaControlPlane` is paused, or that [the provider does not run](troubleshooting.md#there-are-no-conditions).

[Conditions](reference/conditions.md#deleting) lists every reason.

## Never delete a LodiaControlPlane alone

While its `Cluster` lives, an admission policy of the provider refuses that, so that no wrong selector or GitOps tool does it by accident.
It still happens where the policy is gone or not in force yet, or where [the CRD is deleted](install.md#take-the-provider-away).

The cluster then goes on running, and the `LodiaControlPlane` waits with `DeletionNotConfirmed`.
But Cluster API no longer drains a machine that it removes, and leaves its `Node` behind.
Within a week it also loses its access to the cluster.

So pause the `Cluster` at once, which stops every rollout and every `MachineHealthCheck`:

```sh
kubectl -n demo patch cluster demo --type merge -p '{"spec":{"paused":true}}'
```

To keep the cluster, [hand its `ControlPlane` over](#hand-the-controlplane-over).
To end it, set `paused` back to `false`, since nothing is deleted while the `Cluster` is paused, and delete the `Cluster`.

A delete in the foreground, as [Argo CD prunes](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#resources-prune-deletion-propagation-policy), usually takes Cluster API's credential and the Secrets `<cluster>-kubeconfig` and `<cluster>-ca` as well.
They come back only with a new `LodiaControlPlane`, and until then no new node can join.

## Hand the ControlPlane over

A new `LodiaControlPlane` can take the running `ControlPlane`, and nothing of the cluster restarts.
The old one waits with `DeletionNotConfirmed`, and the `Cluster` stays paused until the last step.
First mend what deleted the old one, and [see that the policy is there](upgrade.md#see-that-your-clusters-are-guarded), or the new one is deleted as well.

1. Save the manifest, and see that `new.yaml` holds your `spec`:

    ```sh
    kubectl -n demo get lodiacontrolplane demo -o yaml > old.yaml &&
      kubectl patch --local -f old.yaml -o yaml --type merge -p '
    metadata:
      finalizers: [controlplane.lodia.io/lodiacontrolplane]
      ownerReferences: null
      annotations: {controlplane.lodia.io/uid: null, kubectl.kubernetes.io/last-applied-configuration: null}
    ' > new.yaml
    ```

2. Take the owner off the `ControlPlane`, and only then the finalizer off the old object, which goes at once:

    ```sh
    kubectl -n demo patch controlplane demo --type merge -p '{"metadata":{"ownerReferences":null}}' &&
      kubectl -n demo patch lodiacontrolplane demo --type merge -p '{"metadata":{"finalizers":null}}'
    ```

3. Create the new one, and make it the owner:

    ```sh
    kubectl create -f new.yaml
    kubectl -n demo patch lodiacontrolplane demo --type merge -p '{"metadata":{"finalizers":["controlplane.lodia.io/lodiacontrolplane"]}}' &&
      kubectl -n demo patch controlplane demo --type merge -p "
    metadata:
      ownerReferences:
      - apiVersion: controlplane.lodia.io/v1alpha1
        kind: LodiaControlPlane
        name: demo
        uid: $(kubectl -n demo get lodiacontrolplane demo -o jsonpath='{.metadata.uid}')
        controller: true
        blockOwnerDeletion: true
    "
    ```

4. Unpause the `Cluster`, and wait until the new one is `Ready`:

    ```sh
    kubectl -n demo patch lodiacontrolplane demo --subresource=status --type merge -p '{"status":{"externalManagedControlPlane":true}}' &&
      kubectl -n demo patch cluster demo --type merge -p '{"spec":{"paused":false}}' &&
      kubectl -n demo wait lodiacontrolplane demo --for=condition=Ready --timeout=5m
    ```

You may stop after any step, and start over from the first.
What is done already then fails or is done again, and that does no harm.
But finish before you delete the `Cluster`, or the `ControlPlane` stays and runs on.

If GitOps has made the new one already, begin with the second command of step 3.
Its `Ready` says `ObjectsControlledElsewhere`, unless the `Cluster` is paused.

Apply your own manifest once, unchanged, before you take a field out of it, or the field stays in the new object.
With a ClusterClass, and with Argo CD's server-side apply, it stays until you remove it there too.

## Deleting a namespace

This deletes the clusters in it without any confirmation, and etcd's volumes with them.
Lodia shows [how to guard it](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/delete.md#delete-a-namespace).

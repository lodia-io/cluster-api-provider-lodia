# Upgrade Kubernetes

First the control plane, then the workers.

1. Set the newer version in the `LodiaControlPlane`:

    ```sh
    kubectl -n demo patch lodiacontrolplane demo --type merge \
      -p '{"spec":{"version":"v1.38.0"}}'
    ```

2. Wait until every part of the control plane runs it:

    ```sh
    kubectl -n demo wait lodiacontrolplane/demo --timeout=30m \
      --for=jsonpath='{.status.version}'=v1.38.0
    ```

3. Set the same version in `spec.template.spec.version` of each MachineDeployment.

With a [ClusterClass](cluster-class.md) you set `spec.topology.version` of the `Cluster` instead, and Cluster API does all three.

## What happens meanwhile

- Lodia [tries a new minor version on a copy](https://github.com/lodia-io/lodia/blob/f556a8f8ef9af7ff8df160622ea73fc98162f9ae/docs/guides/upgrade-kubernetes.md) before it changes anything, and takes a `Backup` if there is a bucket.
  If you skip minor versions, it goes through each of them in turn.
- The workers that you have go on running.
- Cluster API makes no new machine until the upgrade is done.

After a new minor version, do not wait long with step 3.
Until a MachineDeployment has that minor version, Cluster API makes no new machine for it, neither to scale up nor to replace a broken one.

## If it stops

`Ready` of the `LodiaControlPlane` names what you have to fix, such as a feature gate that the new version no longer has:

```sh
kubectl -n demo get lodiacontrolplane demo \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}{"\n"}'
```

While it only waits, `Progressing` of Lodia's `ControlPlane` says for what:

```sh
kubectl -n demo get controlplane demo \
  -o jsonpath='{.status.conditions[?(@.type=="Progressing")].message}{"\n"}'
```

There is no way back to an older minor version.

## Patches by themselves

With `spec.maintenance.autoUpdate.kubernetesVersion: true` Lodia takes new patch versions on its own.
Then `status.version` can be newer than `spec.version`, and that is fine: workers of the older patch still join.

## Changes that wait for a window

A new release of Lodia waits for a cluster's maintenance window, if it has one, and for its turn among the others.
An edit of the spec lets it in at once.
To let it in without one, [annotate](https://github.com/lodia-io/lodia/blob/f556a8f8ef9af7ff8df160622ea73fc98162f9ae/docs/install/upgrade.md#how-it-reaches-your-clusters) Lodia's `ControlPlane`, which has the `Cluster`'s name.
The provider does not pass annotations on from the `LodiaControlPlane`.

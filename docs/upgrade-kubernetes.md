# Upgrade Kubernetes

First the control plane, then the workers.
Before you start, see that [your release of Lodia runs the version](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/reference/versions.md).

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
   If its infrastructure template names an image, make a new template with an image of that version, and name it [in the same edit](https://cluster-api.sigs.k8s.io/user/guide/lifecycle/upgrades#workers).

With a [ClusterClass](cluster-class.md) you set `spec.topology.version` of the `Cluster` instead, and Cluster API does all three.
An image follows only if [a patch of the class](https://cluster-api.sigs.k8s.io/user/guide/configuration/cluster-class/write-clusterclass#builtin-variables) takes its name from the version.

## What happens meanwhile

- Lodia [tries a new minor version on a copy](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/upgrade-kubernetes.md) before it changes anything, and takes a `Backup` if there is a bucket.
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

Lodia does not go back to an older minor version.
[Start a new cluster](move.md#start-from-a-backup) from the `Backup` that it took before the upgrade instead.
Without a bucket it took none, and there is no way back.

## Patches by themselves

With `spec.maintenance.autoUpdate.kubernetesVersion: true` Lodia takes new patch versions on its own.
Then `status.version` can be newer than `spec.version`, and that is fine: workers of the older patch still join.

## Changes that wait for a window

A new release of Lodia waits for a cluster's maintenance window, if it has one, and for its turn among the others.
An edit of the spec lets it in at once.
To let it in without one, [annotate](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/install/upgrade.md#how-it-reaches-your-clusters) Lodia's `ControlPlane`, which has the `Cluster`'s name.
The provider does not pass annotations on from the `LodiaControlPlane`.

# cluster-api-provider-lodia

The [Cluster API](https://cluster-api.sigs.k8s.io/) control plane provider for [Lodia](https://github.com/lodia-io/lodia): hosted Kubernetes control planes, as pods on a management cluster, one `ControlPlane` object per tenant cluster.

You write a `Cluster` and a `LodiaControlPlane`.
The provider makes Lodia's `ControlPlane` from the two, and reports its state to Cluster API.
Workers join through Cluster API's kubeadm bootstrap provider.

```mermaid
flowchart LR
  C["Cluster<br/>LodiaControlPlane"] -- "this provider" --> L["Lodia's ControlPlane"]
  L -- "Lodia" --> P["API server, controller manager,<br/>scheduler and etcd, as pods"]
  M["MachineDeployment"] -- "Cluster API" --> W["worker nodes"]
  W -- "kubeadm join" --> P
```

## Where to go

| You want to | Read |
|---|---|
| see it work on one machine | [Try it on kind](try-on-kind.md) |
| install the provider | [Install](install.md), [Verify a release](verify-a-release.md), [Upgrade the provider](upgrade.md) |
| run clusters | [Create a cluster](create.md), [Use a ClusterClass](cluster-class.md), [Upgrade Kubernetes](upgrade-kubernetes.md), [Rotate the cluster CA](rotate-cluster-ca.md), [Delete a cluster](delete.md) |
| move or restore a cluster, or the management cluster | [Move and restore](move.md) |
| find out what is wrong | [Troubleshooting](troubleshooting.md), [Conditions](reference/conditions.md) |
| look something up | [Fields and names](reference/fields.md), [The manager](reference/manager.md), [The contract](reference/contract.md) |
| change the provider | [Decisions](decisions/README.md), [Contributing](../CONTRIBUTING.md) |

## What stays yours

- Lodia itself, with its storage, endpoints and backups: [its docs](https://docs.lodia.io) say how to run it.
- The infrastructure provider that makes the workers' machines.
- The network plugin and the other add-ons of each cluster.

## What it does not do

- It makes no Machines for the control plane and has no `replicas`: [`highAvailability`](reference/fields.md#the-spec) takes their place.
- It does not let `clusterctl move` take a cluster [to another management cluster](move.md).
- It does not run [several instances](reference/manager.md#several-instances) on one management cluster.

## Status

Every release so far is a pre-release, and the `v1alpha1` API may change between two of them.
`v0.1.0` comes once Lodia has a stable release.
These pages describe `main`, which can be ahead of the newest release: that one's own pages are [at its tag](https://github.com/lodia-io/cluster-api-provider-lodia/tags).

# Use a ClusterClass

A `LodiaControlPlaneTemplate` holds what the clusters of a class share:

```yaml
apiVersion: controlplane.lodia.io/v1alpha1
kind: LodiaControlPlaneTemplate
metadata:
  name: standard
  namespace: demo
spec:
  template:
    spec:
      highAvailability:
        failureTolerance: Node
      endpoint:
        loadBalancer: {}
```

The class names it:

```yaml
spec:
  controlPlane:
    templateRef:
      apiVersion: controlplane.lodia.io/v1alpha1
      kind: LodiaControlPlaneTemplate
      name: standard
```

The template has every field of a `LodiaControlPlane` but three:

- `version` comes from the `Cluster`, as `spec.topology.version`.
  Write it without a suffix: `v1.38.0`, not `v1.38.0+build.1`.
- `controlPlaneEndpoint` is the provider's.
- `restoreFrom` belongs to one cluster only.

What differs from cluster to cluster comes from [variables and patches](https://cluster-api.sigs.k8s.io/user/guide/configuration/cluster-class/write-clusterclass) of the class.
That is mostly the endpoint: its hostnames, or both hosts of a load balancer with the annotations that ask for them.
The template of the infrastructure needs [the same address](create.md#write-the-address-into-the-infrastructures-object), so patch both from one variable.

## What to leave out

These are for control planes made of Machines, and a `LodiaControlPlane` has no such fields:

| In the class, under `controlPlane` | In the `Cluster`, under `topology.controlPlane` |
|---|---|
| `machineInfrastructure` | `replicas` |
| `readinessGates`, `taints` | `readinessGates`, `taints` |
| the timeouts under `deletion` | the timeouts under `deletion` |
| | `rollout.after` |

## Change a class

An edit of the class, or of its template, reaches every cluster of the class.
Lodia takes it for an edit by the owner: it starts at once, outside every [maintenance window](https://github.com/lodia-io/lodia/blob/v0.1.0-alpha.8/docs/guides/upgrade-kubernetes.md#maintenance-windows), and in all those clusters together.

To go one by one, make a second class and move each cluster to it, by `spec.topology.classRef.name`.

Be careful with the annotations of a load balancer.
If they give it another address, the cluster moves there, but its `Cluster` [keeps the old one](create.md#choose-an-address-that-stays).

## Upgrade Kubernetes

Set `spec.topology.version`.
Cluster API takes one minor version at a time, first on the control plane and then on the workers.
To go further in one edit, list versions in `spec.kubernetesVersions` of the class, at least one for each minor version on the way.
[Upgrade Kubernetes](upgrade-kubernetes.md) says what happens in each step.

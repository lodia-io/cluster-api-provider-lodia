# The contract

How the provider meets Cluster API's [contract for control plane providers](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md), version `v1beta2`, as of Cluster API v1.15.0.

## What it meets

| Rule | Here |
|---|---|
| [Kinds and CRDs](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-controlplanelist-resource-definition) | `LodiaControlPlane` and `LodiaControlPlaneTemplate`, both namespaced, in the group `controlplane.lodia.io` |
| [Contract label](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#all-resources-version) | `cluster.x-k8s.io/v1beta2: v1alpha1` on both CRDs |
| [A group of its own](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#all-resources-api-group) | Cluster API gets its rights to the kinds from an aggregated ClusterRole |
| [Endpoint](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-endpoint) | `spec.controlPlaneEndpoint`, from Lodia's `status.endpoint.apiServer` |
| [Version](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-version) | `spec.version`, `status.version`, and `status.versions` with one entry. A version without its `v` [is refused](../decisions/no-admission-webhooks.md), where the contract wants the `v` added. |
| [Initialization](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-initialization-completed) | `status.initialization.controlPlaneInitialized`, set once and never cleared |
| [Control planes without Machines](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-machines) | `status.externalManagedControlPlane` is always `true` |
| [Conditions](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-conditions) | `Available`, `Ready`, `RollingOut`, `Deleting` and `Paused`: [what each says](conditions.md) |
| [Terminal failures](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-terminal-failures) | no such fields |
| [Kubeconfig](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#cluster-kubeconfig-management) | `<cluster>-kubeconfig`, with a token that Lodia renews and [nobody else uses](../decisions/cluster-api-gets-a-credential-of-its-own.md) |
| [Cluster certificates](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#cluster-certificate-management) | `<cluster>-ca`, [without the key](../decisions/the-ca-secret-holds-no-key.md) |
| [Pausing](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplane-pausing) | `spec.paused` of the `Cluster`, and the annotation `cluster.x-k8s.io/paused` |
| [ClusterClass](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#controlplanetemplate-controlplanetemplatelist-resource-definition) | [`LodiaControlPlaneTemplate`](../cluster-class.md) |
| [Several instances](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#support-for-running-multiple-instances) | `--watch-filter` and `--namespace`, with [limits](manager.md#several-instances) |

For [clusterctl's own contract](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/clusterctl.md) a release has `control-plane-components.yaml` and `metadata.yaml`.

## What it leaves out

| Optional rule | Why |
|---|---|
| `spec.replicas`, the scale subresource and the counters of replicas | A `LodiaControlPlane` has [no number of instances](../decisions/status-mirrors-lodia.md). |
| `machineTemplate`, rollouts, remediation, placement and all else about Machines | There [are none](../decisions/one-lodia-controlplane-per-cluster.md). |
| `clusterctl move` | A hosted control plane [does not move](../decisions/hosted-control-planes-do-not-move.md). |

## What happens, in order

```mermaid
sequenceDiagram
  participant U as You
  participant C as Cluster API
  participant P as this provider
  participant L as Lodia
  U->>C: Cluster, LodiaControlPlane, MachineDeployment
  C->>P: owner reference on the LodiaControlPlane
  P->>L: ControlPlane, ComponentCredential
  L->>P: endpoint, CA, kubeconfig, version, Ready
  P->>C: endpoint, the two Secrets, version, initialized
  C->>C: takes the endpoint into the Cluster, once
  C->>C: makes the Machines and their bootstrap data
  C->>L: a join token, through the kubeconfig
  Note over C,L: each machine runs kubeadm join
```

1. The provider waits for the owner reference, which Cluster API writes.
2. It puts `block-move` and the UID on the `LodiaControlPlane`, and only then makes the `ControlPlane` and the `ComponentCredential` of Cluster API.
3. Lodia builds the control plane, with all that `kubeadm join` reads in the cluster, and a kubeconfig for the credential.
4. Once Lodia is ready and both Secrets are copied, the control plane counts as initialized.
5. Cluster API takes the endpoint into the `Cluster`, if that is still empty.
   The endpoint of the infrastructure's object [comes first](../create.md#write-the-address-into-the-infrastructures-object), if it has one.
6. It makes Machines while a version is reported and no upgrade is on, and for workers of the same minor version.
7. The kubeadm bootstrap provider reads `<cluster>-ca`, and makes a token in the cluster for each machine.

A `Cluster` without `infrastructureRef` counts as having its infrastructure, and all these steps go through.
Its condition `InfrastructureReady` [stays `Unknown`](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_status.go#L395-L405) all the same, with "Please check controller logs for errors", and so does its `Available`.
Look at `ControlPlaneAvailable` instead.

## Versions of the contract

Cluster API knows `v1beta2` since v1.11.
`status.version` goes away with the version after it, which is why `status.versions` is there, too.

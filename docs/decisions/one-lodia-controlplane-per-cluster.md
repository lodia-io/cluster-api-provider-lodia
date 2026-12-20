# A LodiaControlPlane owns one ControlPlane, named after the Cluster, and no Machines

Decided 2026-10-26.

## Decision

- **Each `LodiaControlPlane` owns exactly one `ControlPlane` of Lodia's**, in the same namespace and with the name of the `Cluster`.
- Its spec goes there as it is, field by field under the same names.
  Only the network [comes from the `Cluster`](../reference/fields.md#the-network), and `controlPlaneEndpoint` goes the other way.
- **The provider makes no Machines**, and `status.externalManagedControlPlane` is always `true`.
- It never writes to the `Cluster` or to the infrastructure's object.
- It never writes Lodia's `spec.paused`, which a person can then use in an emergency.

## Why

- An owner has to be in the namespace of what it owns.
- `externalManagedControlPlane` is what Cluster API reads before it deletes a worker.
  Without it the worker is neither drained nor is its Node deleted ([machine_controller.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machine/machine_controller.go#L834-L884)), and nothing says so.
- The spec is converted as a whole, so a new field of Lodia's needs no code here.
- `LodiaControlPlaneTemplate` leaves out what the `Cluster` or the provider sets, and `restoreFrom`, which belongs to one cluster.

## Rejected

- **Naming the `ControlPlane` after the `LodiaControlPlane`:** a ClusterClass gives that one a random name.
- **Writing the endpoint into the infrastructure's object**, as [Kamaji's provider](https://github.com/clastix/cluster-api-control-plane-provider-kamaji/blob/v0.21.0/controllers/kamajicontrolplane_controller_cluster_patch.go#L104-L151) does: that object belongs to the infrastructure provider.

## Consequences

- The `Cluster` has to have a name that Lodia takes, of 32 characters at most.
- An infrastructure provider that sets an endpoint of its own does not fit: the `Cluster` would take that one first.

## Code

- `internal/controller/lodiacontrolplane.go` — `controlPlaneSpec` and `reconcileNormal`, held by `contract_test.go`.
- `api/v1alpha1/crd_test.go` — the spec is Lodia's but for the network and the pause, and the template's is the spec's.

# A LodiaControlPlane owns one ControlPlane, named after the Cluster, and no Machines

Decided 2026-10-26.

## Decision

- **Each `LodiaControlPlane` owns exactly one `ControlPlane` of Lodia's**, in the same namespace and with the name of the `Cluster`.
- Its spec goes there field by field, under the same names.
  An empty object is left out, unless it is a mode of `endpoint`: an apply that empties one [leaves `null`](https://github.com/kubernetes-sigs/structured-merge-diff/issues/305), which the schema refuses.
  Only the network [comes from the `Cluster`](../reference/fields.md#the-network), and `controlPlaneEndpoint` goes the other way.
- **The provider makes no Machines**, and `status.externalManagedControlPlane` is always `true`.
- It never writes to the `Cluster` or to the infrastructure's object.
- It never writes Lodia's `spec.paused`, which a person can then use in an emergency.

## Why

- An owner has to be [in the namespace of what it owns](https://kubernetes.io/docs/concepts/overview/working-with-objects/owners-dependents/#owner-references-in-object-specifications).
- `externalManagedControlPlane` is what Cluster API reads before it deletes a worker.
  Without it the worker is neither drained nor is its Node deleted ([machine_controller.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machine/machine_controller.go#L834-L884)), and nothing says so.
- The spec is converted as a whole, so a new field of Lodia's needs no code here, unless it is an object that says something while it is empty.
- `LodiaControlPlaneTemplate` leaves out what the `Cluster` or the provider sets, and `restoreFrom`, which belongs to one cluster.

## Rejected

- **Naming the `ControlPlane` after the `LodiaControlPlane`:** a ClusterClass [gives that one a random name](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/exp/topology/desiredstate/desired_state.go#L354-L357) by default.
- **Writing the endpoint into the infrastructure's object**, as [Kamaji's provider](https://github.com/clastix/cluster-api-control-plane-provider-kamaji/blob/v0.21.0/controllers/kamajicontrolplane_controller_cluster_patch.go#L104-L151) does: that object belongs to the infrastructure provider.
  This one would also need the right to patch every kind of them.

## Consequences

- The `Cluster` has to have a name that Lodia takes, of 32 characters at most.
- The owner writes the address of the API [into the infrastructure's object](../create.md#write-the-address-into-the-infrastructures-object), too.
  Left without one, an infrastructure provider may [make one up](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/blob/v0.11.2/controllers/kubevirtcluster_controller.go#L176-L210).
  The `Cluster` takes the first valid one, [the infrastructure's](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_phases.go#L217-L228) before [the control plane's](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_phases.go#L330-L341), and never looks again.
  The infrastructure provider may [refuse a change of its endpoint](https://github.com/kubernetes-sigs/cluster-api-provider-openstack/blob/f30ff5f0c8269fc4b932f67304477eb8d29fead5/pkg/webhooks/openstackcluster_webhook.go#L128-L135), so a wrong address is put right in the `Cluster`.
- If the `Cluster` has another address than Lodia's, [`Ready` says so](status-mirrors-lodia.md).

## Code

- `internal/controller/lodiacontrolplane.go` — `controlPlaneSpec` and `reconcileNormal`, held by `contract_test.go` and `emptied_test.go`.
- `api/v1alpha1/crd_test.go` — the spec is Lodia's but for the network and the pause, and the template's is the spec's.

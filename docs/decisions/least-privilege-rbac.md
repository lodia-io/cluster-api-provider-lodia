# The provider's rights come from markers, and its leases stay in its own namespace

Decided 2026-11-11.

## Decision

- The ClusterRole is generated from the `+kubebuilder:rbac` markers.
- **Leader election is not in it.**
  A Role in the manager's namespace grants that, with `get` and `update` only on the manager's own Lease.

## Why

- With Leases in the ClusterRole, the provider could write every Lease of the management cluster.
  Among them are the heartbeats of its nodes, and the leader leases of all other controllers.
- The only Events that it writes are those of leader election.

## Rejected

- **Markers for Leases and Events:** they would go into the ClusterRole, and so hold in every namespace.

## Consequences

- RBAC [cannot limit `create` by name](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#referring-to-resources), so the provider can still create a Lease under any name that is free.
- **These limits stop a mistake, not an attacker.**
  The provider may write `ComponentCredential`s and read their Secrets, so it can be `cluster-admin` of every cluster.
  It also has to create Secrets in every namespace.
  So it can create a token Secret for any ServiceAccount, and read the token that Kubernetes fills in ([tokens_controller.go](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/controller/serviceaccount/tokens_controller.go#L310-L327)).

## Code

- `config/rbac/role.yaml`, which `make generate` writes, and `config/rbac/leader_election_role.yaml`, written by hand.
- `internal/controller/rbac_test.go` — the tests run the controller with these rights and no others.

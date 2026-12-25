# The manager takes the flags of Cluster API's kubeadm control plane provider

Decided 2026-11-11.

## Decision

- The names and the defaults are [that provider's](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controlplane/kubeadm/main.go#L130-L222), with one difference: 10 objects at once and not 100.
- Flags for what is not here are missing: webhooks, feature gates, runtime extensions, clients of etcd and of the clusters, CRD migration, a limit on requests, contention profiling.
- Logging goes through klog, and metrics through Cluster API's own server for them.
- `--namespace` limits the cache.
  `--watch-filter` limits the events, and not the cache.
- A pass may take one minute.

## Why

- cluster-api-operator [turns the fields](https://github.com/kubernetes-sigs/cluster-api-operator/blob/v0.30.0/internal/controller/component_customizer.go#L198-L421) of a provider's `spec.manager` into flags with these names.
  A flag that the manager does not know makes it exit.
- clusterctl's contract [asks for](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/clusterctl.md?plain=1#L215-L259) `--namespace`, and the one for control planes [asks for](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L912-L920) `--watch-filter` too, where several instances run.
- Lodia's objects do not carry the filter's label, so a filter on the cache would hide them.
  The controller looks for the label on their `Cluster` instead.
- With several workers, one cluster whose write hangs does not hold up the others.

## Rejected

- **Logging through zap**, as Lodia does: `--v` and `/debug/flags/v` set klog's level, and zap would not see it.

## Consequences

- [Several instances](../reference/manager.md#several-instances) are still not supported.
- Some fields of `spec.manager` do nothing, or stop the manager.
  [The reference](../reference/manager.md#under-cluster-api-operator) lists them, and a test compares that list with what the operator writes.

## Code

- `cmd/cluster-api-provider-lodia/main.go` — `InitFlags`, held by `main_test.go`, with a copy of the operator's fields.
- `internal/controller/scope_test.go` and `failures_test.go` — the namespace, the filter, the workers and the minute.

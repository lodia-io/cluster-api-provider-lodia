# RollingOut lasts until a change is over, also while it stands still

Decided 2026-12-27.

## Decision

- **`RollingOut` of a `LodiaControlPlane` copies Lodia's `Progressing`**, at any generation, with its reason and message.
- **It is true also with `Failed` and `MaintenanceFailed`**, where `Progressing` is false.
- While a change only waits, it is false, and the message says for what.

## Why

- Cluster API [reads it into the `Cluster`](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_status.go#L905-L925), which without it counts the workers alone, and says `NotRollingOut` while the control plane is upgraded.
- A change that has stopped is not over: some parts may run the new version and others the old one, and somebody has to act.
  Cluster API shows [a scale-down that is blocked](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/proposals/20240916-improve-status-in-CAPI-resources.md?plain=1#L1041-L1043) in the condition of the scale-down, too.
- While a change waits, it does not roll, and that may last for days: until a maintenance window opens, or until somebody upgrades the nodes.

## Rejected

- **`Progressing` as it is:** the `Cluster` would say that nothing rolls out just when an upgrade has stopped and needs somebody.
- **True also while a change waits**, as KubeadmControlPlane [has it](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controlplane/kubeadm/reconcilers/kubeadmcontrolplane/status.go#L249-L330) until every machine is up to date: a `Cluster` that rolls out for a week tells nobody anything.
  It has the message all the same.
- **`spec.version` against `status.version`:** a second source, which knows only of upgrades.

## Consequences

- While something rolls, each new message of `Progressing` is a write to the `LodiaControlPlane`, and one of Cluster API's to the `Cluster`.
- **It is true also while a pod of the control plane is missing**, though nothing changes: Lodia counts only the pods that are available, and its reason and its message are the same for both.
- **With `Paused`, `Unsupported`, `TimeZoneUnsupported`, `WaitingForDatastore`, `WaitingForNodes` or `ControllerManagerHeld` it is false also in the middle of a change.**
  `Progressing` then says that alone, and `status.version` which version still runs.
- If Lodia gets another reason for a change that has stopped, `report` needs it.

## Code

- `internal/controller/lodiacontrolplane.go` — `report`, held by `report_internal_test.go`.

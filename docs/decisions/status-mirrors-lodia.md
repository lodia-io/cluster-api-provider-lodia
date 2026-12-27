# The status is Lodia's, and there are no replica counts

Decided 2026-10-26, what `Ready` names on 2026-11-29, `EndpointMismatch` on 2026-12-23, and a failed apply on 2026-12-25.

## Decision

- **`Available` copies Lodia's `Reachable`**, at any generation.
- **`Ready` takes the first of these that applies:**
    1. What the provider cannot write, as `ObjectsControlledElsewhere` or `Refused`.
    2. Lodia's `Ready`, if it is false at the current generation and its reason does not begin with `WaitingFor`.
    3. `EndpointMismatch`, if the `Cluster` has another endpoint than Lodia's.
       Another name of `apiServer.certSANs` counts as right, whatever the port.
    4. Lodia's `Progressing`, if it is false at the current generation with `Unsupported`, `Failed`, `MaintenanceFailed` or `TimeZoneUnsupported`.
    5. Lodia's `Ready` at the current generation.
    6. `Unknown`, with `LatestGenerationNotObserved`, while Lodia's `Ready` is about an older generation.
- **A `True` becomes that `Unknown` while the provider's own apply of the `ControlPlane` fails**, since the stored one may lack the last edit.
- **`RollingOut` copies Lodia's `Progressing`**, and [stays true when a change stops](rolling-out-lasts-until-a-change-is-over.md).
- **`controlPlaneInitialized` is set once**, when Lodia's `Ready` is first true and both Secrets are copied.
- `status.version` is Lodia's `status.kubernetes.version`, the oldest that any part runs.
- **There is no `spec.replicas`**, no scale subresource, no selector and no counter.

## Why

- Cluster API acts on `Available` alone, and [wants it to hold](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L731-L734) through upgrades and disruption.
  `Reachable` asks the living endpoint, which an edit of the spec does not take down.
- `Ready` is for the owner.
  Lodia's own `Ready` stays true while a refused edit waits or an upgrade has stopped, since the cluster still serves.
  Only `Progressing` then says what the owner has to fix.
- A part that does not work comes first, since somebody has to get up for it.
- A node that cannot join is worse than an edit that is refused, and neither ends by itself.
  So `EndpointMismatch` comes before `Progressing`.
- A new node joins only through a name or an address [on the API server's certificate](https://github.com/kubernetes/kubernetes/blob/v1.37.3/cmd/kubeadm/app/discovery/token/token.go#L123-L136).
  Lodia puts `certSANs` there, so such a name is a way of the owner's own and no mistake.
  The name at which the API answers may stand there as well: with that one, only the port can be wrong.
- What Lodia only waits for does not come first, since it may wait for the owner.
  A new `ControlPlane` with a version that Lodia does not run waits for ever with `WaitingForTarget`, and `Unsupported` is the cause.
- Lodia has no number of instances to give: `highAvailability` is a tolerance of failures, and the counts follow from it.

## Rejected

- **`Available` only at the current generation:** every edit would make the `Cluster` unavailable for a moment.
- **Lodia's `Ready` of an older generation:** it is about a spec that nobody wants any more.
- **Only some of the four reasons:** each one left out hides a state behind `LatestGenerationNotObserved` or a `True`.
- **Holding `controlPlaneInitialized` back until the two endpoints agree:** an owner may have a way that the provider does not know, and the cluster would then never get a worker.
- **`Available` false as well while they differ:** Cluster API acts on it, and the control plane works.
- **Cluster API's annotation that [skips the checks](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machineset/machineset_preflight.go#L247-L285) before a Machine is made**, to have workers sooner: it would also let them join during an upgrade.

## Consequences

- A cluster that starts from a `Backup` is initialized only at its release, when [its kubeconfig comes](cluster-api-gets-a-credential-of-its-own.md).
- Without a version Cluster API [makes no worker](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machineset/machineset_preflight.go#L180-L187), so `status.version` has to come as soon as Lodia has one.
- If Lodia gets another reason that the owner has to fix, `ownerFixes` needs it.
- A `KubeadmConfig` may [name an address of its own](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/reconcilers/kubeadmconfig/kubeadmconfig_controller.go#L1331-L1342), which the provider does not read.
  `Ready` then says `EndpointMismatch` although nodes join, until the `Cluster` has the right address, too.
- The instances of a MachinePool share [one `KubeadmConfig`](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machinepool/machinepool_controller_phases.go#L246-L247), which keeps the address that it was made with.
  Once the `Cluster` has the right one, `Ready` is true, and the pool's new instances still call the wrong one.
- A `Cluster` that names the API server's Service gets `EndpointMismatch` although its nodes join, unless `certSANs` names it.
- A ClusterClass must not set [what stands for replicas](../cluster-class.md#what-to-leave-out).

## Code

- `internal/controller/lodiacontrolplane.go` — `report`, `callsElsewhere` and `ownerFixes`, held by `report_internal_test.go` and `report_test.go`.

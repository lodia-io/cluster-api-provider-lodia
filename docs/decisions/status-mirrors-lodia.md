# The status mirrors Lodia's: Available follows Reachable, Ready follows Ready at the current generation or the Progressing that stops a change, and there are no replica counts

Decided 2026-10-26; `Ready` at an older generation takes the verdict of Lodia's `Progressing` that stops a change since 2026-11-29.

## Decision

- `Available` mirrors Lodia's `Reachable` at any generation: its status, reason and message.
- `Ready` mirrors Lodia's `Ready` at the `ControlPlane`'s current generation: its status, reason and message, a `True` under a refusal at rest included.
- While Lodia's `Ready` describes an older generation and Lodia's `Progressing` at the current generation is `False` with the reason `Failed` or `MaintenanceFailed`, `Ready` is `False` with `Progressing`'s reason and message.
  Otherwise, while Lodia's `Ready` describes an older generation, `Ready` is `Unknown` with the reason `LatestGenerationNotObserved`.
- `status.initialization.controlPlaneInitialized` is set the first time Lodia's `Ready` is `True`, at any generation, on a pass that has copied both Secrets, and is never cleared.
- `status.versions` and `status.version` come from Lodia's `status.kubernetes.version`, once Lodia reports one; `versions` holds that one entry.
- There is no `spec.replicas`, no scale subresource, no `status.selector` and none of the counters.
- The provider's own reasons, the verdicts it writes where it cannot write, are in [the condition table](../README.md#lodiacontrolplane).

## Why

- Cluster API's contract reads only a control plane's `Available`, mirrored into the `Cluster`'s `ControlPlaneAvailable`, and asks that it hold through disruption and lifecycle operations ([conditions][cp-conditions], [mirror][cs-available]).
  Its status proposal leaves `Ready` on higher-level objects to where it has a well-defined meaning ([proposal][capi-ready]).
  So `Available` says that the tenant serves, and `Ready` `True` says that the current spec is served with every change taken up.
- Lodia's `Ready` describes the oldest generation its inputs describe, so `True` at the object's generation means available with every change taken up ([Lodia's rule][lo-ref-ready-generation]).
- Under a refusal while the tenant serves, Lodia keeps `Ready` `True` with the refusal's reason at the generation it describes, and `Progressing` `False`, `Failed`, at the object's generation, names the refusal: its message is the type, reason and message of the condition that stops the change ([refusals][lo-ref-refusals], [Progressing][lo-ref-progressing], [Ready][lo-ref-ready], [independent-controllers][lo-independent]).
  An owner's refused edit therefore keeps Lodia's `Ready` at the older generation for as long as the refusal stands, and `LatestGenerationNotObserved` would never end and never name it.
  `MaintenanceFailed` is the same verdict for a change Lodia started ([Progressing][lo-ref-progressing]).
- The initialization latch is kept as Cluster API keeps the `Cluster`'s ([Cluster controller][cl-cp]), and the contract reads it ([initialization][cp-init]).
- Without a version no worker is ever created, since the MachineSet's preflight holds every new Machine while the control plane reports none ([what Cluster API needs](../README.md#a-version-in-status)).
  Lodia's `status.kubernetes.version` is the oldest version any part of the control plane runs ([field reference][lo-ref-kubernetes]).
- Replica counts belong to the contract only together with `spec.replicas`, the scale subresource, `status.selector`, the four counters and a replica count per version entry ([replicas][cp-replicas], [version][cp-version]).
  Lodia's availability is a failure tolerance (`highAvailability`) with replica counts derived from it, not one number of instances.

## Rejected

- Gating `Available` on the generation, as `Ready` is — `Reachable` probes the live endpoint, which a change to the spec does not take down, and the contract asks that `Available` hold through disruption.
- Mirroring Lodia's `Ready` of an older generation — it describes a spec that is no longer the owner's.
- Taking the refusal's own reason out of `Progressing`'s message — a message is no contract; `Progressing`'s reason and message are.
- `False` for a refusal at rest at the current generation — Lodia serves the current spec, and says so.
- The MachineSet preflight's skip annotation, to start workers before Lodia reports a version — it also turns off the gating of upgrades.

## Consequences

- Cluster API leaves the `Cluster`'s control plane counters empty ([setControlPlaneReplicas][cs-replicas]).
- A topology or a ClusterClass must not set what the missing replica fields stand for; [the contract table](../README.md#the-contract-as-built) lists it.

## Code

- `internal/controller/lodiacontrolplane.go` — `report` writes the conditions, the initialization and the versions.
- `internal/controller/report_internal_test.go` — `TestTheControlPlaneStatusIsReportedToTheLodiaControlPlane`.
- `internal/controller/report_test.go` — `TestReadyIsMirroredOnlyAtTheCurrentGeneration`, `TestARefusedEditOverATenantThatServesIsNamedInReadyUntilItEnds`, `TestReadyAtAnOlderGenerationInitializes`, `TestInitializationWaitsForBothSecrets`, `TestAControlPlaneWithNoStatusIsNotYetReported` and `TestTheVersionIsLodiasAndFollowsItPastTheFirstCopy`.

<!-- Cluster API v1.15.0-beta.0 -->
[cp-replicas]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L298-L373
[cp-version]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L375-L443
[cp-init]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L641-L691
[cp-conditions]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L715-L759
[capi-ready]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/proposals/20240916-improve-status-in-CAPI-resources.md?plain=1#L195-L215
[cl-cp]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_phases.go#L251-L350
[cs-replicas]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_status.go#L121-L175
[cs-available]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_status.go#L450-L494

<!-- Lodia at f91168b -->
[lo-ref-kubernetes]: https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/docs/api/controlplane.md?plain=1#L78

<!-- Lodia at fc8af0c -->
[lo-ref-refusals]: https://github.com/lodia-io/lodia/blob/fc8af0cce478166fc243b2273e2d0d47e79fc448/docs/api/controlplane.md?plain=1#L117
[lo-ref-progressing]: https://github.com/lodia-io/lodia/blob/fc8af0cce478166fc243b2273e2d0d47e79fc448/docs/api/controlplane.md?plain=1#L138
[lo-ref-ready]: https://github.com/lodia-io/lodia/blob/fc8af0cce478166fc243b2273e2d0d47e79fc448/docs/api/controlplane.md?plain=1#L142
[lo-ref-ready-generation]: https://github.com/lodia-io/lodia/blob/fc8af0cce478166fc243b2273e2d0d47e79fc448/docs/api/controlplane.md?plain=1#L144
[lo-independent]: https://github.com/lodia-io/lodia/blob/fc8af0cce478166fc243b2273e2d0d47e79fc448/docs/decisions/independent-controllers.md?plain=1#L62-L69

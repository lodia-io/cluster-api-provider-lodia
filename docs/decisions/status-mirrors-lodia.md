# The status mirrors Lodia's: Available follows Reachable, Ready names what Lodia's Progressing gives the owner to fix or follows Ready at the current generation, and there are no replica counts

Decided 2026-10-26; `Ready` names what Lodia's `Progressing` gives the owner to fix since 2026-11-29.

## Decision

- `Available` mirrors Lodia's `Reachable` at any generation: its status, reason and message.
- `Ready` mirrors Lodia's `Ready` while that is `False` at the `ControlPlane`'s current generation with a reason that does not start with `WaitingFor`, its status, reason and message, a deleting `ControlPlane`'s `Deleting` among them ([Lodia's rule][lo-ref-ready-generation], [decide][lo-decide-deleting]).
- Otherwise `Ready` is `False` with the reason and message of Lodia's `Progressing` while that is `False` at the current generation with a reason Lodia gives as what the owner has to fix, `Unsupported`, `Failed`, `MaintenanceFailed` or `TimeZoneUnsupported` ([the order][lo-ref-progressing-order]), whatever else Lodia's `Ready` is: `True` or `Unknown` at any generation, absent, `False` at an older one, or `False` at the current one with a reason that starts with `WaitingFor`.
- Otherwise `Ready` mirrors Lodia's `Ready` at the current generation, its status, reason and message, and is `Unknown` with the reason `NotYetReported` while Lodia has none and `LatestGenerationNotObserved` while Lodia's `Ready` describes an older generation.
- `status.initialization.controlPlaneInitialized` is set the first time Lodia's `Ready` is `True`, at any generation, on a pass that has copied both Secrets, and is never cleared.
- `status.versions` and `status.version` come from Lodia's `status.kubernetes.version`, once Lodia reports one; `versions` holds that one entry.
- There is no `spec.replicas`, no scale subresource, no `status.selector` and none of the counters.
- While the `LodiaControlPlane` itself is being deleted, unless paused, `Ready` and `Available` are `False`, `Deleting` with one fixed message and mirror nothing, and `Deleting` says what holds the deletion ([deleting-says-what-holds-the-deletion](deleting-says-what-holds-the-deletion.md)).
- The provider's own reasons, the verdicts it writes where it cannot write, are in [the condition table](../README.md#lodiacontrolplane).

## Why

- Of the conditions the provider writes, Cluster API acts on `Available` alone: it mirrors it into the `Cluster`'s `ControlPlaneAvailable`, and the contract asks that it hold through disruption and lifecycle operations ([conditions][cp-conditions], [mirror][cs-available]).
  It mirrors `Ready` into the `Cluster`'s deprecated v1beta1 `ControlPlaneReady`, which nothing acts on ([mirror][cl-cp-ready], [getter][v1beta1-getter]), and `clusterctl describe` lists it among the shown conditions, with `Available` on the control plane's row ([row][tree-row], [conditions][tree-conditions]).
- Cluster API's status proposal drops `Ready` from higher-level objects, a control plane among them, for `Available` ([proposal][capi-ready]); the provider keeps `Ready` as a condition of its own.
- `Available` says that the tenant serves, and a version step's progress is `status.version` ([a version in status](../README.md#a-version-in-status)).
  `Ready` `True` is Lodia's `Ready` `True` at the current generation, "available with every change taken up" in Lodia's words ([Lodia's rule][lo-ref-ready-generation]), with nothing that `Progressing` gives the owner to fix; a change of the ServiceAccount issuer that Lodia keeps back, `DiscoveryUnsupported` or `TooManyIssuers` on `APIServerReady`, leaves it `True` ([Ready][lo-ref-ready]).
- Lodia's `Ready` does not name what the owner has to fix: under a refusal while the tenant serves it stays `True` with the refusal's reason at the generation it describes, the older one for as long as an owner's refused edit stands ([refusals][lo-ref-refusals], [Ready][lo-ref-ready], [independent-controllers][lo-independent]), and a version step that stops leaves it as it is ([readiness][lo-independent-availability], [a step that fails][lo-upgrade-fails]).
  Lodia's `Progressing` names it at the object's generation ([newCondition][lo-new-condition], [Progressing][lo-ref-progressing]); under `Failed` its message is the type, reason and message of the condition that stops the change ([quoted][lo-quoted]).
  So one rule names every state that Lodia's `Progressing` gives the owner to fix, whatever Lodia's `Ready` is but a part that does not serve at the current generation.
- A part that does not serve at the current generation outranks what the owner has to fix, a load balancer that reports no address aside: Lodia's `Ready` `False` at the object's generation names the first input that is not `True` and pages ([Ready][lo-ref-ready], [independent-controllers][lo-independent]), and its message names every other input in trouble after `; also`, a refusal among them ([readyOf][lo-ready-also]).
  What `Progressing` names is lost only while that `False` stands.
  A `False` at an older generation does not outrank it: it describes a spec that is no longer the owner's, and the edit `Progressing` names may be what fixes it, or what holds it.
  Lodia counts such a load balancer as awaited, whether it never had an address or lost it ([reasons][lo-awaited], [Workloads][lo-no-address]), and `Available` names a failed probe of the endpoint.
- An input that is awaited, `False` with a reason `WaitingFor<X>` in Lodia's convention ([reasons][lo-awaited]), may wait on what the owner has to fix, so it does not hide it: a `ControlPlane` created with a `spec.version` of a minor Lodia does not run gets no target version, and Workloads waits for one with `WaitingForTarget` for as long as the version stands ([decide][lo-unsupported-target], [Workloads][lo-waiting-target], [imagesOf][lo-target-unset]).
- The initialization latch is kept as Cluster API keeps the `Cluster`'s ([Cluster controller][cl-cp]), and the contract reads it ([initialization][cp-init]).
- Without a version no worker is ever created, since the MachineSet's preflight holds every new Machine while the control plane reports none ([what Cluster API needs](../README.md#a-version-in-status)).
  Lodia's `status.kubernetes.version` is the oldest version any part of the control plane runs ([field reference][lo-ref-kubernetes]).
- Replica counts belong to the contract only together with `spec.replicas`, the scale subresource, `status.selector`, the four counters and a replica count per version entry ([replicas][cp-replicas], [version][cp-version]).
  Lodia's availability is a failure tolerance (`highAvailability`) with replica counts derived from it, not one number of instances.

## Rejected

- Gating `Available` on the generation, as `Ready` is — `Reachable` probes the live endpoint, which a change to the spec does not take down, and the contract asks that `Available` hold through disruption.
- Mirroring Lodia's `Ready` of an older generation — it describes a spec that is no longer the owner's.
- Taking the refusal's own reason out of `Progressing`'s message — a message is no contract; `Progressing`'s reason and message are.
- Lodia's `True` for a refusal at rest or a stopped version step — it names nothing the owner must do, and that the tenant serves `Available` already says.
- `Progressing`'s verdict over Lodia's `Ready` `False` at the current generation with a reason that does not start with `WaitingFor` — it would hide a part that does not serve.
- Every `False` of Lodia's `Ready` at the current generation before `Progressing`'s verdict — it names a wait instead of its cause, `WaitingForTarget` instead of `Unsupported` for as long as a `ControlPlane` created with a `spec.version` of a minor Lodia does not run keeps it.
- A subset of Lodia's reasons for what the owner has to fix — each one left out leaves a state that `LatestGenerationNotObserved` or a `True` hides for as long as it stands, `Unsupported` over a refused edit or under a running operator that does not run the tenant's minor among them.
- The MachineSet preflight's skip annotation, to start workers before Lodia reports a version — it also turns off the gating of upgrades.

## Consequences

- Cluster API leaves the `Cluster`'s control plane counters empty ([setControlPlaneReplicas][cs-replicas]).
- A topology or a ClusterClass must not set what the missing replica fields stand for; [the contract table](../README.md#the-contract-as-built) lists it.

## Code

- `internal/controller/lodiacontrolplane.go` — `report` writes the conditions, the initialization and the versions.
- `internal/controller/report_internal_test.go` — `TestTheControlPlaneStatusIsReportedToTheLodiaControlPlane`.
- `internal/controller/report_test.go` — `TestReadyIsMirroredOnlyAtTheCurrentGeneration`, `TestARefusedEditOverATenantThatServesIsNamedInReadyUntilItEnds`, `TestADeletingControlPlanesDeletingIsMirroredOverTheFailureBeforeTheDelete`, `TestReadyAtAnOlderGenerationInitializes`, `TestInitializationWaitsForBothSecrets`, `TestAControlPlaneWithNoStatusIsNotYetReported` and `TestTheVersionIsLodiasAndFollowsItPastTheFirstCopy`.

<!-- Cluster API v1.15.0-beta.0 -->
[cp-replicas]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L298-L373
[cp-version]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L375-L443
[cp-init]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L641-L691
[cp-conditions]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L715-L759
[capi-ready]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/docs/proposals/20240916-improve-status-in-CAPI-resources.md?plain=1#L191-L217
[cl-cp]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_phases.go#L251-L350
[cl-cp-ready]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_phases.go#L300-L308
[v1beta1-getter]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/util/deprecated/v1beta1/conditions/unstructured.go#L53-L59
[tree-row]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/internal/util/tree/tree.go#L750-L758
[tree-conditions]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/internal/util/tree/tree.go#L359-L377
[cs-replicas]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_status.go#L121-L175
[cs-available]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/reconcilers/cluster/cluster_controller_status.go#L450-L494

<!-- Lodia at f91168b -->
[lo-ref-kubernetes]: https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/docs/api/controlplane.md?plain=1#L78

<!-- Lodia at acd22a7, v0.1.0-alpha.3 -->
[lo-ref-refusals]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L127
[lo-ref-progressing]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L148
[lo-ref-ready]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L152
[lo-ref-ready-generation]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L154
[lo-ref-progressing-order]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L156
[lo-independent]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/decisions/independent-controllers.md?plain=1#L63-L70
[lo-independent-availability]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/decisions/independent-controllers.md?plain=1#L56-L58
[lo-upgrade-fails]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/decisions/upgrades-and-maintenance-windows.md?plain=1#L38
[lo-quoted]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/decide.go#L683-L688
[lo-decide-deleting]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/decide.go#L111-L113
[lo-new-condition]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/lifecycle.go#L393-L395
[lo-ready-also]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/lifecycle.go#L345-L353
[lo-awaited]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/conditions.go#L28-L31
[lo-unsupported-target]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/lifecycle/decide.go#L282-L290
[lo-waiting-target]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/workloads/workloads.go#L527-L533
[lo-target-unset]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/workloads/workloads.go#L794-L796
[lo-no-address]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/internal/controller/workloads/workloads.go#L1595-L1596

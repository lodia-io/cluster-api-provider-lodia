# The status is Lodia's, and there are no replica counts

Decided 2026-10-26, and what `Ready` names on 2026-11-29.

## Decision

- **`Available` copies Lodia's `Reachable`**, at any generation.
- **`Ready` takes the first of these that applies:**
    1. Lodia's `Ready`, if it is false at the current generation and its reason does not begin with `WaitingFor`.
    2. Lodia's `Progressing`, if it is false at the current generation with `Unsupported`, `Failed`, `MaintenanceFailed` or `TimeZoneUnsupported`.
    3. Lodia's `Ready` at the current generation.
    4. `Unknown`, with `LatestGenerationNotObserved`, while Lodia's `Ready` is about an older generation.
- **`controlPlaneInitialized` is set once**, when Lodia's `Ready` is first true and both Secrets are copied.
- `status.version` is Lodia's `status.kubernetes.version`, the oldest that any part runs.
- **There is no `spec.replicas`**, no scale subresource, no selector and no counter.
- **An update of a `ControlPlane` brings a pass only when it changes what a pass reads of it or applies to it.**
  That is its generation, deletion timestamp, owner references, the Cluster's label, the confirmation of its deletion, `status.endpoint`, `status.kubernetes.version` and the conditions `Ready`, `Reachable` and `Progressing`.
  A creation, a deletion and the resync bring one as before.

## Why

- Cluster API acts on `Available` alone, and wants it to hold through upgrades and disruption.
  `Reachable` asks the living endpoint, which an edit of the spec does not take down.
- `Ready` is for the owner.
  Lodia's own `Ready` stays true while a refused edit waits or an upgrade has stopped, since the cluster still serves.
  Only `Progressing` then says what the owner has to fix.
- A part that does not work comes first, since somebody has to get up for it.
- What Lodia only waits for does not come first, since it may wait for the owner.
  A new `ControlPlane` with a version that Lodia does not run waits for ever with `WaitingForTarget`, and `Unsupported` is the cause.
- Lodia has no number of instances to give: `highAvailability` is a tolerance of failures, and the counts follow from it.

## Rejected

- **`Available` only at the current generation:** every edit would make the `Cluster` unavailable for a moment.
- **Lodia's `Ready` of an older generation:** it is about a spec that nobody wants any more.
- **Only some of the four reasons:** each one left out hides a state behind `LatestGenerationNotObserved` or a `True`.
- **Cluster API's annotation that skips the checks before a Machine is made**, to have workers sooner: it would also let them join during an upgrade.

## Consequences

- A cluster that starts from a `Backup` is initialized only at its release, when [its kubeconfig comes](cluster-api-gets-a-credential-of-its-own.md).
- Without a version Cluster API makes no worker, so `status.version` has to come as soon as Lodia has one.
- `Ready` may name a cause that lies in Lodia's `Progressing` while Lodia's own `Ready` is true.
- If Lodia gets another reason that the owner has to fix, `ownerFixes` needs it.
- If a pass reads another part of the `ControlPlane`, `readsChanged` needs it, or that part changes without a pass.
- A ClusterClass must not set [what stands for replicas](../cluster-class.md#what-to-leave-out).

## Code

- `internal/controller/lodiacontrolplane.go` — `report` and `ownerFixes`, held by `report_internal_test.go` and `report_test.go`.
- `internal/controller/reads.go` — `readsChanged`, held by `reads_internal_test.go`.

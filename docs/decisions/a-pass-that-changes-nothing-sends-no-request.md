# A pass that has nothing to change sends no request

Decided 2026-12-20.

## Decision

- **What the provider writes is watched:** the `ControlPlane`, the `ComponentCredential` and both copies, and so is the Secret that the copies come from.
- **An object is applied when its input has changed, or when it is no longer as the provider's last apply left it.**
  The provider remembers the input of that apply, and the API server's record of it in `managedFields`.
  One that is being deleted is not applied at all.
- **The cache is believed only where it shows that nothing is to be written.**
  Before a write, the object is read past the cache.
- **The cache keeps what a pass reads:** of `managedFields` the provider's own entry, and of a Secret the metadata without labels and annotations.
  kubectl keeps the data of a Secret in an annotation.

## Why

- Lodia writes a `ControlPlane`'s status dozens of times until a cluster is ready, and each write starts a pass.
  With requests in every pass, the provider sent more than 400 for one cluster.
- A field that somebody changes or removes leaves the record of whoever applied it ([update.go](https://github.com/kubernetes-sigs/structured-merge-diff/blob/v6.4.2/merge/update.go#L131-L151)).
  So one comparison covers a spec, a label, an owner reference, and the data of a Secret that the cache does not have.
- The record also has the time of the apply, which shows an older one of the provider's own that lands late.
- A cache that lags behind then costs a read, or an apply that changes nothing, and never a wrong write.

## Rejected

- **Comparing the `resourceVersion`:** every status write of Lodia's changes it, and so does a label that somebody adds.
- **Leaving out the events that change nothing for the provider:** a pass costs nothing, and a field that such a filter forgets would leave a cluster standing.
- **Noting the last apply on the object itself:** somebody could change the note, too.
- **Caching only the Secrets that the provider needs:** a cache takes one selector for a kind, and Lodia's Secret has another label than the copies.

## Consequences

- A provider that starts remembers nothing, so its first pass applies each object once, unless it is being deleted.
- A copy that somebody changes or deletes is put right at once.
- The memory of the provider grows with the number of Secrets that it may watch.
- That time has whole seconds, so an older apply that lands in the same second as the newer one is not noticed.
- The API server makes the record [before mutating admission](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/endpoints/handlers/patch.go#L708), so a field that a webhook changes is not noticed.
  Once the webhook is gone, such a field is put right when the input changes or the provider starts again.

## Code

- `internal/controller/lodiacontrolplane.go` — `current`, `settled`, `recordOf` and `apply`, held by `requests_test.go`.
- `test/e2e/join_test.go` — the bound on the requests until a cluster is initialized.

---
paths:
  - "internal/controller/**"
---

# The controller

- An object that the provider applies, or copies to, is read past the cache, through `Reconciler.APIReader` (the manager's API reader), before the pass decides on it, as `current` does.
  A source that the provider copies from is read so only when its metadata in the cache differs from what the last copy was made from, as `copySecret` does: [the decision](../../docs/decisions/objects-of-another-controller-are-left-alone.md) says why.
- A write that the object shows as done is not sent again, as `applyOwned` and `copySecret` do through `Reconciler.sent`.
  It never stands in for the read of the first bullet: it decides on what the pass has just read.

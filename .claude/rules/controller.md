---
paths:
  - "internal/controller/**"
---

# The controller

- An object that the provider applies, or copies from, is read past the cache, through `Reconciler.APIReader` (the manager's API reader), before the pass decides to write it, as `current` and `copySecrets` do: [the decision](../../docs/decisions/objects-of-another-controller-are-left-alone.md) says why.
- A pass with nothing to write sends no request: the cache is believed only where it shows that nothing is to be written, and `apply` is the one place that records what was written: [the decision](../../docs/decisions/a-pass-that-changes-nothing-sends-no-request.md) says why.

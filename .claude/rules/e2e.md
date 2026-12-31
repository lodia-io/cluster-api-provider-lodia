---
paths:
  - "test/**"
  - ".github/workflows/**"
  - "Makefile"
  - "internal/controller/move_test.go"
---

# The e2e suite and the tests that drive clusterctl

Why: [e2e-on-a-named-cluster](../../docs/decisions/e2e-on-a-named-cluster.md).

- **A test without the build tag `e2e` that drives clusterctl, or loads the kubeconfig that `KUBECONFIG` names, calls `clusterctlproxy.TrapTheDefaultKubeconfig(t)` first.**
  Without it a fallback to the current context reaches a live cluster, as on 2026-11-13.
  The files with the tag rely on the guard and on `E2E_KUBECONFIG`.
- **A wait runs on a context that its step made with `within`, from a field of the test's bounds.**
  Where the step reports the error of a call on it, it joins `context.Cause` of that context, so that the failure names the bound.
  These end at a bound of their own: a docker call, the dump, the unpause of `pauseCycle`, helm's `--wait`, and clusterctl's wait for the providers.
- **A `rest.Config` of the suite has its `QPS` at `clusterctlproxy.NoRateLimit`**, or goes to `clusterctlproxy.New` or `NewClient`, which set it.
  An envconf is made by `newEnvconf` alone.
- **A new or longer bound is a field of the set of its test:** `boundSet`, `upgradeBoundSet`, `minorBoundSet` or `rotationBoundSet`.
  It raises `E2E_TIMEOUT` of the target and `timeout` of the job by hand, and [nothing checks that](../../test/e2e/README.md#change-how-long-a-step-may-wait).
- **A new call into clusterctl** joins `Init`, `Move` and `ApplyUpgrade` in the tests that hold their timeouts.
- **A new job that runs the suite** needs all of these:
    - a build tag and a set of bounds of its own;
    - its name in the rule of the suite's recipe in the `Makefile`, with `E2E_TAGS`, `E2E_TIMEOUT`, `E2E_RUN` and a cluster `capl-e2e-<name>`;
    - a run of `make lint` with its tags;
    - an entry in the matrix of `ci.yml`, or a workflow of its own like `nightly-rotation.yml` if it is too long for every pull request;
    - its tags in `jobs` of `test/e2e/guard_test.go` and in `test/clusterctlproxy/proxy_test.go`.

---
paths:
  - "test/**"
  - ".github/workflows/**"
  - "Makefile"
  - "internal/controller/move_test.go"
---

# The e2e suite and the tests that drive clusterctl

- A test outside the tagged suite that drives clusterctl, or loads the kubeconfig that `KUBECONFIG` names, calls `clusterctlproxy.TrapTheDefaultKubeconfig(t)` first, as the tests of `test/e2e/clusterctl_test.go`, `test/clusterctlproxy` and `internal/controller/move_test.go` do: on 2026-11-13 a mutant's fallback to clusterctl's own proxy loaded the current context and reached a live cluster ([decision](../../docs/decisions/e2e-on-a-named-cluster.md)).
  The tagged suite, the files of `test/e2e` with the build tag `e2e`, calls it nowhere and relies on `E2E_KUBECONFIG` and on its guard, which points `KUBECONFIG` at no file.
- A wait that takes its bound from the context it runs on (`pollUntil`, `apply`, `clusterctlproxy.MoveUntilBlocked` and the others that [`test/e2e/README.md`](../../test/e2e/README.md) lists) runs on a context that the same step made with `within` from a field of the test's set of bounds, and a step that reports the failure of a call on it joins `context.Cause` of that context to the error, so that the failure names the bound ([decision](../../docs/decisions/e2e-on-a-named-cluster.md)).
  A docker call, the dump, the unpause of `pauseCycle`, helm's `--wait --timeout 5m` inside `installLodia` and clusterctl's wait for the providers inside the install and the upgrade end at a bound of their own, which the README gives.
- A `rest.Config` of the suite has its `QPS` at `clusterctlproxy.NoRateLimit`, or goes to `clusterctlproxy.New` or `clusterctlproxy.NewClient`, which set it, and an envconf is made by `newEnvconf` alone, which gives it a client of such a config.
- A new or longer bound is a field of the set of the test that waits, `boundSet` in `bounds_test.go` for the join test, `upgradeBoundSet` in `upgrade_test.go` and `minorBoundSet` in `minor_test.go`, and raises `E2E_TIMEOUT` of its target in the `Makefile` and `timeout` of its entry in the matrix of `ci.yml` by hand: only a step's own failure writes the artifacts, so the bounds have to add up to less than `-timeout`, and `-timeout` to less than the job's `timeout-minutes`, and nothing checks it.
- A new job that runs the suite is a build tag of its own, a name in the rule of the suite's recipe in the `Makefile` with its target-specific `E2E_TAGS`, `E2E_TIMEOUT`, `E2E_RUN` and `E2E_CLUSTER`, an entry of the matrix of the `e2e` job in `ci.yml` with its `target` and `timeout`, a set of bounds, a run of `make lint` with its tag set, and an entry of `jobs` in `test/e2e/guard_test.go`, which `TestEachTargetThatRunsTheSuiteCreatesAClusterOfItsOwnThatTheGuardAccepts` and `TestATargetThatRunsOneTestRunsATestThatItsBuildTagsCompile` read; the second holds that a `-run` of the target names a test that one file declares under the target's tags.
  The tests that drive clusterctl hold `ApplyUpgrade` as they hold `Init` and `Move`, and a new call joins them.
- The suite accepts only its own kind cluster, whose context starts with `kind-capl-e2e`, never Lodia's `kind-lodia-e2e*`; a new target creates its cluster, `capl-e2e-upgrade` for `make e2e-upgrade` and `capl-e2e-minor` for `make e2e-minor`, after `make e2e-cluster` accepted the name ([`test/e2e/README.md`](../../test/e2e/README.md)).

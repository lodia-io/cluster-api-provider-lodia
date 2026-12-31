# The e2e suite runs only against its own kind cluster, and bounds every wait

Decided 2026-11-09, the jobs for an upgrade and for a minor version on 2026-11-15, and the one for a rotation on 2026-12-31.

## Decision

- **The suite reads the kubeconfig that `E2E_KUBECONFIG` names, and never the current context.**
  It wants one context in it, named `kind-capl-e2e…`, with a server on this host.
  Then it points `KUBECONFIG` at no file, so that a client without a kubeconfig of its own fails.
- **A test outside the suite that drives clusterctl sets a trap first:** `KUBECONFIG` names a cluster that never answers, and a request to it fails the test.
- **The provider is installed through clusterctl**, from the same render as a release, and Lodia from its chart at `LODIA_COMMIT`.
- **Every wait has a bound of its own.**
  The bounds of a job add up to less than the `-timeout` of its `go test`, and that is less than the job's `timeout-minutes`.
- **Four jobs, each on its own cluster**: a join, an upgrade from the last release, a new minor version, and a rotation of the cluster CA ([what they prove](../../test/e2e/README.md)).
- **The rotation runs at night**, and on a pull request only if that changes its test or its page, since it takes longer than any other.
- `make release-check` refuses a tag while the upgrade does not start from the newest release below it.

## Why

- On 2026-11-13 a test run reached a live cluster: a broken client of clusterctl fell back to the current context.
- Users install through clusterctl, and only so are its labels and its inventory there to test.
- Only a step that fails writes the artifacts.
  If `go test` gives up first, there are none.
- A management cluster holds one instance of the provider, so the release and the build under test cannot share one.
- The upgrade starts from a pinned release.
  If a test asked for the newest one, every open pull request would fail after each release.

## Rejected

- **Cluster API's `test/framework`:** it expects a `KubeadmControlPlane`, wants Ginkgo, and brings 42 more modules, against 8 for `sigs.k8s.io/e2e-framework`.
- **The prefix of Lodia's suite:** its run would upgrade Lodia in this one's cluster.
- **A step to the next patch version**, in the first job: it has none of what only a minor version brings, as the preflight, the rehearsal and the `Backup`.
- **A limit of requests in the suite's clients:** near the end of a bound, client-go's refuses a request with an error that does not name the bound.

## Consequences

- The suite [does not run on a Mac directly](../../test/e2e/README.md#run-one-yourself).
- A new wait adds its bound to the job's set, and somebody raises `E2E_TIMEOUT` and the job's timeout by hand.
- A new `rest.Config` of the suite needs `clusterctlproxy.NoRateLimit`.
- The pinned release moves by hand after each release.

## Code

- `test/e2e/guard.go`, held by `guard_test.go`, also against the names that `make` accepts.
- `test/clusterctlproxy` — the trap and the clients without a limit.
- `test/e2e/bounds_test.go`, `upgrade_test.go`, `minor_test.go` and `rotation_test.go` — the bounds.
- `test/pin` — the release that the upgrade starts from.

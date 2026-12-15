# CLAUDE.md

cluster-api-provider-lodia is the Cluster API control plane provider for Lodia: a `LodiaControlPlane` per `Cluster` owns one Lodia `ControlPlane`, and worker nodes join through Cluster API's kubeadm bootstrap provider.
The fact that frames everything: **the provider builds nothing of a control plane**.
It writes one Lodia `ControlPlane` and two Secrets per `Cluster`, and reports Lodia's status in the form Cluster API's control plane contract reads.

## Where truth lives

- `docs/README.md` — what the provider is and does: the objects, the contract as built, a pass, the manager, installation, `clusterctl move`.
  A change to behaviour updates it in the same commit.
- `docs/decisions/` — indexed in `docs/README.md`.
  Read the relevant ones before changing the API, a condition, a grant or a security property; a decision is changed in its file, never worked around in code.
- `test/e2e/README.md` — the end-to-end suite: what it installs, its steps and its bounds.
- `CONTRIBUTING.md` — build, test, commits and cutting a release.
- `todo.md` — findings and work waiting for triage.
- Lodia's `docs/README.md` and `docs/decisions/` at the commit `LODIA_COMMIT` of the `Makefile`, which is also the commit of the version of `go.lodia.io/lodia/api` in `go.mod` and in `api/go.mod`: the one a pseudo-version names, or the one a release's tag points at.
- The platform rules of Segla's handbook apply to how we work (https://gitlab.com/segla/handbook/-/blob/main/README.md): decisions in the format of `writing/decisions.md`, documentation layout from `writing/docs-layout.md`.

## Working from a task

A task's body is its work order (handbook `process/work-orders.md`).
Read **Authority** first; **Out of scope** is binding, findings outside it go to `todo.md`; a task is not Done until **Landing** is paid: the docs above, in the same change.

## Commands

- The repository is two Go modules, the manager at the root and the API in `api/`: `go build`, `go vet` and `go test` run in the directory of the module they are for, and `go test ./...` from the root does not reach `api/`.
- `make generate` — deepcopy functions, the CRDs in `api/crds`, and the controller's ClusterRole in `config/rbac/role.yaml`; commit the result.
- `make verify` — the one check whose exit code says a change is done: generated files current, both modules tidy, `config/default` rendered and checked, and compared with the components of the release that `test/pin/previous-release.yaml` names, `metadata.yaml`, the release's render with no push, lint and unit and envtest tests of both modules.
  It needs `origin/main` fetched, and CI runs it on every pull request.
  It does not validate `.github/renovate.json5`: CI runs `npx --yes --package renovate@44.257.9 -- renovate-config-validator --strict` beside it, so run that when the file changes.
- `make e2e` — the suite in `test/e2e` on a kind cluster of its own; it refuses any other cluster (`docs/decisions/e2e-on-a-named-cluster.md`), and CI runs it.
- `make e2e-upgrade` — the upgrade from the previous release, which `test/pin/previous-release.yaml` names, to the tree's build, on a kind cluster of its own; CI runs it too.
- `make e2e-minor` — a minor step of a Cluster's control plane, v1.36.4 to v1.37.0, with a second MachineDeployment held until Lodia has run it, on a kind cluster of its own; CI runs it too.
- `make release-check TAG=vX.Y.Z` — refuses a tag before it is pushed, a tag at or below a published release of its line, a local `vX.Y.Z` or `api/vX.Y.Z` that is missing or at another commit, and a commit whose upgrade pin is not the newest published release below the tag.
- Cluster API moves in both `go.mod` files: `go get sigs.k8s.io/cluster-api/api@vX` in `api/`, `go get sigs.k8s.io/cluster-api/api@vX sigs.k8s.io/cluster-api@vX` in the root, then `go mod tidy` in each.
  `sigs.k8s.io/cluster-api@vX` alone leaves `sigs.k8s.io/cluster-api/api` at the old version.
  Lodia's `go.lodia.io/lodia/api` moves the same way, with `LODIA_COMMIT` in the `Makefile`; `TestTheAPIModulePinsWhatTheMainModuleDoes` fails when the two `go.mod` files differ on either module.

## Layout

- `api/crds/*.yaml`, `config/rbac/role.yaml` and `api/v1alpha1/zz_generated.deepcopy.go` are generated and never edited; `make verify` fails when `make generate` changes them.
- Only `suite_test.go`, `install_test.go`, `steps_test.go`, `join_test.go`, `upgrade_test.go`, `minor_test.go` and the two `lodia_*_test.go` in `test/e2e` carry the build tags `e2e`, `upgrade` and `minor`: `make e2e` runs `e2e` without `upgrade` or `minor`, `make e2e-upgrade` both `e2e` and `upgrade`, and `make e2e-minor` both `e2e` and `minor`.
  `go test ./...` runs the rest of `test/e2e` as unit tests.
- `test/build` holds the tests that read what `make -n verify` plans and the render of `config/default`, the `go.mod` files, `api/crds/Kustomization`, the `Makefile` itself and `.github/workflows/ci.yml`; `hack/releasecheck` holds those that read the release targets of the `Makefile` and `.github/workflows/release.yml`, beside the code of `make release-check`; no end-to-end job runs either (`CONTRIBUTING.md`, "Build and test").
- Docs tests, so a change to the docs can fail a test: `test/docs/names_test.go` reads every tracked Markdown file for names of the API group that the API does not define, and holds that `docs/README.md` and `docs/decisions/hosted-control-planes-do-not-move.md` name the UID annotation and `CopyOfAnotherObject`; `cmd/cluster-api-provider-lodia/main_test.go` reads the operator's fields under their headings in `docs/README.md` and requires its sentence that several instances of the provider are not supported; `test/docs/readme_test.go` holds the two install blocks of `README.md` equal to those under With clusterctl in `docs/README.md`.

## Rules

- English everywhere in the repository, one sentence per line in Markdown; diagrams are mermaid inside Markdown.
- A claim about Cluster API, Lodia or Kubernetes carries a link to its source at a tag or a commit, Cluster API's at the pin in `go.mod`.
  No source, no claim.
- No admission webhooks: validation is CEL in the CRD schema (`docs/decisions/no-admission-webhooks.md`).
- Nothing in tests or tooling ever targets the current kube context: the e2e takes a named kubeconfig or refuses to run, and the rules for tests that drive clusterctl are in `.claude/rules/e2e.md`.
- Lodia's API is imported from `go.lodia.io/lodia/api`, never copied.
- Commits follow conventional commits (`feat:`, `fix:`, `docs:`, `chore:`), signed and signed off, with no generated attribution trailers.

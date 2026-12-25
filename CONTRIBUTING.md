# Contributing to cluster-api-provider-lodia

[`docs/`](docs/README.md) says how to run the provider, and [`docs/decisions/`](docs/decisions/README.md) why it is built this way.
A pull request that changes behaviour updates both in the same change, and one that goes against a decision changes the decision's file first.
Taking part means following the [code of conduct](CODE_OF_CONDUCT.md).

## Build and test

You need Go and [golangci-lint](https://golangci-lint.run/), at the versions in `go.mod` and [`ci.yml`](.github/workflows/ci.yml), and on Linux a C compiler for the race detector.
The end-to-end tests also need [Docker and Helm](test/e2e/README.md#run-one-yourself), and the targets that sign or check a release `cosign`, `gh` and `jq`.
Every other tool runs through `go tool` or `go run`.

| Command | Does |
|---|---|
| `make generate` | writes the deepcopy functions, the CRDs in `api/crds` and the ClusterRole in `config/rbac/role.yaml`; commit the result |
| `make verify` | says whether a change is done: generated files, both `go.mod`, the manifests and what they change since the last release, `metadata.yaml`, the release's images without a push, lint, and the unit and envtest tests |
| `make e2e`, `make e2e-upgrade`, `make e2e-minor` | run the [end-to-end tests](test/e2e/README.md), each on a kind cluster of its own |
| `make release-components` | builds the manager's image and writes `out/control-plane-components.yaml`; with `KO_PUSH=false` it pushes nothing |

`make verify` needs `origin/main` fetched.
With cold Go caches it takes minutes, since it builds the images for both platforms.

The repository holds two Go modules, the manager at the root and the API in `api/` ([project-home](docs/decisions/project-home.md)).
The `make` targets run both, but `go test ./...` from the root does not reach `api/`.

CI runs `make verify` and the three end-to-end targets on every pull request and on `main`.
Two more things run only there:

- `renovate-config-validator` for `.github/renovate.json5`, with the command in [`ci.yml`](.github/workflows/ci.yml): run it when the file changes.
- `make verify` with a version of envtest that does not exist, which has to fail.
  It shows that nothing in the `Makefile` makes `make` ignore errors, which no test that `make` runs can show.

## Docs

- A page is for someone who runs the provider: one task or one question, in plain words and short sentences.
  `go test ./test/docs` fails on a sentence of more than 30 words, on a page of more than 700, or 2,000 in a reference, and on a relative link that leads nowhere.
- Each fact once, in its home, and a link to it elsewhere.
  Only the README repeats how to install the provider, which a test compares, and what a cluster looks like.
- A decision says what was decided, why, what was rejected and what follows, as it stands now.
  Every claim in it about Cluster API, Lodia or Kubernetes carries a source, at the version that `go.mod` pins.
- Markdown uses one sentence per line.

## Commits

- [Conventional commits](https://www.conventionalcommits.org/): `feat:`, `fix:`, `docs:`, `chore:`.
- Every commit is signed off: its `Signed-off-by` line certifies the [Developer Certificate of Origin](https://developercertificate.org/).
  `git commit -s` adds the line; the DCO check on a pull request refuses a commit without one.

## Builds of `main`

The job `publish` of [`ci.yml`](.github/workflows/ci.yml) publishes each commit of `main` at which all other jobs passed ([how to install one](docs/install.md#a-build-of-main)).
When that job fails for a cause outside the commit, re-run it: a release needs the whole run green.

Pin Lodia only at a commit that Lodia has published, since [the install page](docs/install.md#a-build-of-main) names its chart.

## Release a version

A release is two signed, annotated tags at one commit, `vX.Y.Z` and `api/vX.Y.Z`, which a maintainer cuts ([why](docs/decisions/releases-through-clusterctl.md)).
[`release.yml`](.github/workflows/release.yml) runs on the first one and publishes the release.

1. If the tag starts a new minor version, merge a pull request first that adds its series to `metadata.yaml`.
2. Move the version in the pages that `git grep -l <the version they name> docs` lists to the new one, so that `docs/` at the tag describes that release.
   Wait until CI is green for that commit on `main`.
3. Tag it:

    ```sh
    git tag -s -m vX.Y.Z vX.Y.Z <sha>
    git tag -s -m api/vX.Y.Z api/vX.Y.Z <sha>
    ```

4. Run `make release-check TAG=vX.Y.Z`, with `COMMIT=<sha>` if it is not `HEAD`.
   It reads GitHub with `GITHUB_TOKEN`, or with `gh auth token`, and names each rule that is not met.
   Then delete both local tags, fix the cause and tag again.
5. Push both at once, and no other tag with them: GitHub [starts nothing](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#push) for more than three.

    ```sh
    git push --atomic origin vX.Y.Z api/vX.Y.Z
    ```

6. Once the release is out, write the notes above those that `release.yml` made (`gh release edit vX.Y.Z --notes-file <file>`): `## What is new`, what a user gains, each with its pull request, then `## Before you upgrade`, what a user has to do or will see.
7. Let the next release be tested against it, in a pull request:
    - download its two files with their bundles, and [verify them](docs/verify-a-release.md);
    - write the version and the `shasum -a 256` of both into [`test/pin/previous-release.yaml`](test/pin/previous-release.yaml), and remove `upgrade` there if it is set.

From the push until the release is out, `clusterctl upgrade plan` and `apply` fail on every management cluster that has the provider, whichever provider is upgraded.
clusterctl sees the new tag through the Go proxy, and does not find its files yet.

### When a run fails

- **The cause is outside the commit**, as the registry or a permission: run the failed job again.
  It runs the tag's own commit again, its `release.yml` and `Makefile` included.
- **The cause is in the commit:** fix it on `main`, move the pages on to the next version as in step 2, and tag it: `v0.1.0-alpha.8` after `v0.1.0-alpha.7`.
- **Never move or delete a pushed tag**, not even one that has no release ([why](docs/decisions/releases-through-clusterctl.md#why)).

### Signing

The job signs and attests with the identity of its own run, so there is no key to keep.
It checks the signatures before it attests anything: once the image has an attestation, `cosign verify` would take that for the signature, and a missing one would not show.

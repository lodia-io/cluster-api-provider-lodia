# A release is a GitHub release that clusterctl and cluster-api-operator read

Decided 2026-11-11, and the list of the steps on 2026-12-26.

## Decision

- **A release has two files for both tools**, `control-plane-components.yaml` and `metadata.yaml`, and the image `ghcr.io/lodia-io/cluster-api-provider-lodia`, which the first names by its digest.
- The components are `config/default` rendered by kustomize.
- **A person makes the tags**, signed, on a green commit of `main`, and pushes them once `make release-check` passes.
- **The steps are a list with boxes**, [`RELEASE.md`](../../RELEASE.md), copied into the description of the release's pull request and ticked there.
- **The API module gets the same version at the same commit**, as `api/vX.Y.Z`.
- **A pushed tag is never moved or deleted.**
  A mistake gets the next version.
- **`metadata.yaml` only grows.**
  A new minor version enters it by a pull request before its first tag.
- The release job signs the image and the files, attests how they were built, and then checks both [as a user would](../verify-a-release.md), before it publishes.
- **Each commit of `main` is published, too**, once all of `ci.yml` is green at it, as Lodia's are: the same image and components, signed.
  Its version is `v0.0.0-<time>-<commit>`, [Go's form](https://go.dev/ref/mod#pseudo-versions) for a commit with no release before it, and its components go to the branch `builds`.
  It is [for trying things out](../install.md#a-build-of-main), and nothing deletes it.
- There are only pre-releases until Lodia has a stable release and the provider is built on it.
- Renovate moves dependencies and the tools of the build, but not Lodia's API, Cluster API, what Cluster API pins, or the Kubernetes of the tests.

## Why

- `clusterctl upgrade plan` looks in the newest `metadata.yaml` for the version that a management cluster runs.
  If it is not there, the plan fails for all the providers of that cluster ([upgrader_info.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/upgrader_info.go#L51-L123)).
- The Go proxy keeps the first content that it served for a version, so a moved `api/` tag [breaks every build](https://go.dev/ref/mod#checksum-database) that fetches it anew.
- Between the push of a tag and the end of the job, clusterctl sees a version without a release.
  So everything that can be checked is checked before the push.
- What comes after the push is easily forgotten, so each list begins with the boxes of the last release.
- Lodia's pre-releases rename fields that pass through the provider.
- A new version of Lodia or of Cluster API also moves `LODIA_COMMIT`, what the e2e installs and the links of the docs, which Renovate cannot do.
- A fix on `main` helps nobody until the next release, unless it can be installed.
  CloudNativePG, too, [commits the manifests of its `main`](https://github.com/cloudnative-pg/cloudnative-pg/blob/3658afdca567fa63410b6b6c9212bc4de91383f7/.github/workflows/continuous-delivery.yml), to a repository of their own.

## Rejected

- **A GitHub release for the newest build:** its tag would move with each merge, and `git fetch --tags`, which `make release-check` runs, fails on a tag that moved.
- **A Helm chart**, as Lodia has: clusterctl reads a file of manifests.
- **An issue for each release**, as [Cluster API](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/.github/ISSUE_TEMPLATE/release_tracking.md) has: a release here is one pull request and two tags.
- **release-please:** the line in `metadata.yaml` would still be written by hand.
- **A private repository until the first stable release:** everybody would need a token for `clusterctl upgrade`, whichever provider they upgrade.

## Consequences

- **An upgrade through clusterctl leaves things behind**, so a release must not count on them being gone:
    - [cluster-scoped objects](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/components.go#L133-L215) and [CRDs](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/upgrader.go#L468-L476) that the new release no longer has;
    - [fields](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/components.go#L123-L129) that it no longer sets in an object.
- A ClusterRoleBinding with another `roleRef` fails the upgrade, since Kubernetes [does not let it change](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/apis/rbac/validation/validation.go#L206).
- A security fix passes Renovate's limits, for the modules that otherwise move by hand, too.
- `v0.1.0-alpha.1` has no signatures.
- A release is no OCI artifact until clusterctl can read one ([`todo.md`](../../todo.md)).

## Code

- `.github/workflows/release.yml` and the `release-*` targets of the `Makefile`, held by `hack/releasecheck/release_test.go`.
- The job `publish` of `.github/workflows/ci.yml` and the target `publish-build` — the build of each commit of `main`, held by `hack/releasecheck/mainbuild_test.go`.
- `hack/releasecheck` — `make release-check` and the check of `metadata.yaml`.
- `test/components/upgrade.go` — compares the render with the last release, for what an upgrade would leave behind or fail on.
- `.github/renovate.json5`.

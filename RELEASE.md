# Release the provider

These steps go into the description of the release's pull request, the last one before the tag, and are ticked there, also after the merge.
Write what it changes into `body.md`, then open it with the steps below that:

```sh
sed -n '/^## /,$p' RELEASE.md >> body.md
gh pr create --title "chore: build on Lodia v<lodia>" --body-file body.md
```

How a release is built, and what to do when a run fails, is in [CONTRIBUTING](https://github.com/lodia-io/cluster-api-provider-lodia/blob/main/CONTRIBUTING.md#release-a-version).

## Before the tag

- [ ] Every box of the last release's pull request is ticked: `git log -1 --format=%s v<last>` names it.
- [ ] A new minor version has its series in `metadata.yaml`.
- [ ] [Lodia's newest release](https://github.com/lodia-io/lodia/releases) is pinned, and the pages name it and link into it.
  The last command prints what `LODIA_COMMIT` in the `Makefile` has to be:

    ```sh
    (cd api && go get go.lodia.io/lodia/api@v<lodia> && go mod tidy)
    go get go.lodia.io/lodia/api@v<lodia> && go mod tidy
    git ls-remote https://github.com/lodia-io/lodia 'refs/tags/v<lodia>^{}'
    ```

  `go test ./test/docs` finds each link that is left behind.
- [ ] What Lodia changed between the two pins is followed: its API, reasons and messages, the values of its chart, and what the pages say of it.
  `make generate` takes over its schema, and `go test ./...` in `api/` finds each rule of `spec` that still differs.
- [ ] All words that changed since the last release are read together, in `git diff v<last> origin/main`: pages, descriptions of the API, comments and messages.
  `todo.md` is read whole.
  Each pull request was reviewed alone, and one can make untrue what another says: this one mends that.
- [ ] The pages that `git grep -l v<last> docs` lists name the new version.
- [ ] This pull request is merged, and at its merge `ci.yml` is green, `publish` too.

## The tag

- [ ] The two signed tags are made at that merge:

    ```sh
    git fetch origin main
    git tag -s -m v<version> v<version> <commit>
    git tag -s -m api/v<version> api/v<version> <commit>
    ```

- [ ] `make release-check TAG=v<version> COMMIT=<commit>` passes.
  If not, it says which rule is not met: mend that, delete both tags and make them again.
- [ ] Both are pushed at once, which cannot be undone: `git push --atomic origin v<version> api/v<version>`.
  No other tag goes with them, since GitHub [starts nothing](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#push) for more than three.
- [ ] [`release.yml`](https://github.com/lodia-io/cluster-api-provider-lodia/actions/workflows/release.yml) is green.
  Until then `clusterctl upgrade plan` and `apply` fail on every management cluster that has the provider, whichever provider is upgraded.
  clusterctl sees the new tag through the Go proxy, and does not find its files yet.
  CONTRIBUTING says [what to do when the run fails](https://github.com/lodia-io/cluster-api-provider-lodia/blob/main/CONTRIBUTING.md#when-a-run-fails).

## After the tag

- [ ] The notes stand above those that `release.yml` made: `## What is new`, what a user gains, each with its pull request, then `## Before you upgrade`, what a user has to do or will see.
  They name the release of Lodia that it is built on, which is upgraded first.
  The second command replaces the whole text, so write above what the first one saves:

    ```sh
    gh release view v<version> --json body --jq .body > notes.md
    gh release edit v<version> --notes-file notes.md
    ```

- [ ] A pull request moves `test/pin/previous-release.yaml` to this release, so that the next one is tested against it.
  [Verify both files](https://github.com/lodia-io/cluster-api-provider-lodia/blob/main/docs/verify-a-release.md) before you write their `shasum -a 256`, and remove `upgrade` there if it is set.

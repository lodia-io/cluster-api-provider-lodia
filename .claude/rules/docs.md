---
paths:
  - "docs/**"
  - "context7.json"
  - "README.md"
  - "CONTRIBUTING.md"
  - "test/docs/**"
  - "test/e2e/README.md"
---

# The documentation

- A page is for someone who runs the provider, perhaps at night with an alert: one task or one question, what to type first, and how to see that it worked.
- It leaves out how the provider does it inside, measurements, lists of tests and reasons: the code, the tests, commit messages and `docs/decisions/` hold those.
- What Lodia's docs say is linked and not told again.
- Plain words and short sentences: `test/docs` fails on a sentence of more than 30 words and on a page of more than 700, in a decision too.
  A page to look things up in may have 2,000: `docs/reference/` and `test/e2e/README.md`.
- A decision is for someone about to change what it decides: what was decided, why, what was rejected and what follows, as it stands now.
  What a comment, a test or a rule says already stays out of it, and a decision that somebody would look up by itself gets a file and a line in `docs/decisions/README.md`.
- A change replaces text: when a page grows, something in it goes.
- Links inside the repository are relative, and `test/docs` follows them.
  A link into Lodia names the release that `go.mod` pins, or `LODIA_COMMIT` while that is no release, and no line numbers, so that a new release is one replacement.
- `context7.json` says which pages [Context7](https://context7.com/docs/library-owners) gives to coding agents, and the rules that they get with them.
  A rule there repeats what a page says, so change both.
- Other tests read pages, too:
    - `cmd/cluster-api-provider-lodia/main_test.go` reads the lists of fields in `docs/reference/manager.md`;
    - `test/e2e/crds_test.go` gives the manifests of `README.md`, `docs/create.md`, `docs/cluster-class.md`, `docs/try-on-kind.md` and `docs/rotate-cluster-ca.md` that start with `apiVersion` to the CRDs, and holds those of Cluster API's Docker provider against its testdata;
    - `test/e2e/handover_test.go` reads the commands of "Hand the ControlPlane over" in `docs/delete.md`, and the e2e runs them;
    - `test/e2e/rotation_page_test.go` reads the manifest and the commands of `docs/rotate-cluster-ca.md`, and `make e2e-rotation` runs them;
    - `test/docs` compares the install blocks of `README.md` with `docs/install.md`, and looks for names of the API group that the API does not define.

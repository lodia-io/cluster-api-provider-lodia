# The provider has a repository, two Go modules, an API group and a name of its own

Decided 2026-10-26.

## Decision

- **Home:** `github.com/lodia-io/cluster-api-provider-lodia`, public, under Apache-2.0 and with the DCO, as [Lodia](https://github.com/lodia-io/lodia/blob/795589c48fe326793cbd04b076586de500c29475/docs/decisions/project-home.md).
- **Go modules:** the manager is `go.lodia.io/cluster-api-provider-lodia`.
  The API is a module of its own in `api/`, with the types in `v1alpha1` and the CRDs in `crds`.
- **Both modules require the same versions** of Lodia's API and of Cluster API's.
- **API group:** `controlplane.lodia.io`.
  The finalizer and the annotations are named under it.
- **clusterctl knows the provider as `lodia`**, so its manifests carry the label `cluster.x-k8s.io/provider: control-plane-lodia`.
  Its variables start with `LODIA_`.

## Why

- A platform that imports the types gets no controller-runtime, and no controllers of Cluster API.
- The versions agree because the tests of the API compare its CRDs with Lodia's, while the e2e runs the Lodia that the manager names.
- clusterctl's [rules for names](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/clusterctl.md?plain=1#L34-L82) make `lodia` of an organization and a product with the same name.

## Rejected

- **The group `controlplane.cluster.x-k8s.io`**, which [is for](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#all-resources-api-group) the providers of the Kubernetes SIGs.

## Consequences

- A group of its own needs `config/rbac/aggregated_role.yaml`, which gives Cluster API's controllers their rights to the kinds.
- The API's `k8s.io/*` modules cannot be older than those of Cluster API's API module, although Lodia's are.
- The manager's `go.mod` replaces the API module with `./api`, so a build needs no tag.
  For the same reason `go install` at a version does not work: the manager ships as an image.
- `go test ./...` in the root does not reach `api/`.
- If clusterctl's built-in list gives the provider another name, the label has to change with it ([`todo.md`](../../todo.md)).

## Code

- `go.mod` and `api/go.mod`, held by `TestTheAPIModulePinsWhatTheMainModuleDoes` in `test/build`.
- `api/v1alpha1/groupversion_info.go` — the group.
- `config/default/kustomization.yaml` — the label.

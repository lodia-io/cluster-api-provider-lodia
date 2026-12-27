# Cluster API gets a credential of its own

Decided 2026-12-18.

## Decision

- **The provider makes the `ComponentCredential` `<cluster>.cluster-api`, with `access: ClusterAdmin`.**
  Lodia answers with a token of a ServiceAccount in the cluster, `kube-system/lodia-cluster-api`, in a Secret.
  Its key `value` is copied to `<cluster>-kubeconfig`, and its key `ca.crt` to `<cluster>-ca`.
- **It is made together with the `ControlPlane`.**
  Lodia issues its token [as soon as the cluster gives access](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/decisions/a-credential-per-component.md).
- **Nobody else uses it.**
  People ask Lodia with a `KubeconfigRequest`, and every other component gets [a `ComponentCredential` of its own](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/guides/access.md#for-a-component).

## Why

- Cluster API's contract says that this kubeconfig [must not be shared with other users or applications](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md#cluster-kubeconfig-management).
- A leaked one is ended by deleting one object, and nobody else loses access.
  The provider makes it again, and Cluster API reads the Secret anew on a 401 ([cluster_cache.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controllers/clustercache/cluster_cache.go#L538-L551)).
- A `ClusterResourceSet` applies whatever its author puts in ([clusterresourceset_controller.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/clusterresourceset/clusterresourceset_controller.go#L375-L424)), so no fewer rights are enough.

## Rejected

- **The key `kubeconfig` of the same Secret:** it names files beside it, for a pod that mounts the Secret.
- **A condition for it:** the credential's own `Ready` says what it waits for.

## Consequences

- The kubeconfig names the API server's Service, so it works only inside the management cluster.
- A cluster that starts from a `Backup` gets its token at the release.
  `controlPlaneInitialized` turns true then, and the workers come after it.
- What Lodia writes into that Secret is copied at once, into both copies.
  A new CA of the cluster, which only a person can put in, gets there [within ten minutes](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/internal/controller/pki/componentcredential.go).
- While the provider is stopped, the cluster is paused, or its `LodiaControlPlane` waits to be deleted, the copies do not follow a renewal.
  Cluster API then keeps its access for six days, or for at least half of a shorter `service-account-max-token-expiration`.

## Code

- `internal/controller/lodiacontrolplane.go` — `applyCredential` and `copySecrets`, held by `credential_test.go`.

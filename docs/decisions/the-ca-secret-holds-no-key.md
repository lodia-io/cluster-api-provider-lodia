# The Secret <cluster>-ca holds no key

Decided 2026-10-26.

## Decision

- `<cluster>-ca` has `tls.crt`, the CA of the cluster's API, or the old one and the new while Lodia rotates it, and no `tls.key`, nor anything that stands in for one.
- The key stays in a Secret that only Lodia reads.

## Why

- A worker needs no key: the kubeadm bootstrap provider [takes the hash of each certificate](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/reconcilers/kubeadmconfig/kubeadmconfig_controller.go#L1311-L1323), and nothing else.
- That provider keeps the data of every such Secret in memory ([setup.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/setup/setup.go#L48-L75)).
  The key would be there, and within reach of everybody who may read the namespace's Secrets.

## Rejected

- **A made-up `tls.key`**, so that older releases of Cluster API take the Secret: the provider asks for a release that does not need it.

## Consequences

- **The provider needs Cluster API v1.15.0 or later.**
  Before [#14389](https://github.com/kubernetes-sigs/cluster-api/pull/14389) the kubeadm bootstrap provider wanted a key even for a worker, and every join failed with `missing key data`.
  The v1.14 line does not have the change, v1.14.5 included.

## Code

- `internal/controller/lodiacontrolplane.go` — `copySecrets`.
- `internal/controller/contract_test.go` — `TestCABPKTakesTheCASecretWithoutAKeyAndPinsEachCAInIt` runs the code of the kubeadm bootstrap provider on the Secret.
  `TestAClusterGetsItsControlPlaneAndTheContract` holds that no Secret of the provider's has a private key.

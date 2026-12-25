# The kubeadm bootstrap provider may read a LodiaControlPlane, through a binding to its user

Decided 2026-11-09.
The binding is a workaround, and [`todo.md`](../../todo.md) says what ends it.

## Decision

- A ClusterRole grants `get` on `lodiacontrolplanes` and nothing else.
- A ClusterRoleBinding gives it to the kubeadm bootstrap provider.
  Its subject is of `kind: User`, with the name that a ServiceAccount signs in under: `system:serviceaccount:<namespace>:<name>`.
- [Two variables](../install.md#variables) set the namespace and the name.

## Why

- That provider reads the control plane's version to fill in files with `contentFormat: Template`.
  Its own role lets it read a `KubeadmControlPlane` only ([kubeadmconfig_controller.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/reconcilers/kubeadmconfig/kubeadmconfig_controller.go#L81-L85)), and it [takes in no role of others](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/config/rbac/kustomization.yaml#L1-L6).

## Rejected

- **A subject of `kind: ServiceAccount`:** clusterctl sets the namespace of every subject that has one to the provider's own ([components.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/repository/components.go#L350-L362)).
  The subject would name an account that does not exist.

## Consequences

- If the variables are left out at an upgrade, the binding names the default account again.
  Only workers with such files then fail to join.
- clusterctl [does not delete](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/components.go#L133-L215) the binding with the provider, nor when a release stops shipping it.

## Code

- `config/rbac/kubeadm_bootstrap_role.yaml` and `kubeadm_bootstrap_role_binding.yaml`, held by `test/components`.
- The e2e asks the API server whether the real account may `get` and may not `update`, and joins a worker with such a file.

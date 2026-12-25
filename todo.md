# To do

- Tag `v0.1.0`, which ends the pre-releases `v0.1.0-alpha.N`, once Lodia has a stable release and the provider's pin has moved to it.
  After `v0.1.0`, restate the pre-releases where they are stated:
    - the status in `README.md` and in `docs/README.md`;
    - `docs/upgrade.md`, which says to name the version, since `clusterctl upgrade plan` offers no pre-release;
    - `docs/decisions/releases-through-clusterctl.md`, which says that there are only pre-releases;
    - `CONTRIBUTING.md`'s "When a run fails", whose next version is a pre-release.
- Move the e2e to Kubernetes 1.38, `previousKubernetes` and `newestKubernetes` in `test/e2e/testdata_test.go`, once kind publishes a node image `kindest/node:v1.38.*`.
  Until then no e2e runs a cluster on 1.38 through the provider.
- Compare `.golangci.yml` with Lodia's copy at `LODIA_COMMIT` in `verify` and fail on any difference, once Lodia's file is the canonical one again.
  Lodia's copy differs by `modernize`'s `disable: [embedlit]`, and by the first lines of its header, which the provider words for itself.
- Ship the kubeadm bootstrap provider's access to `LodiaControlPlane`s (`config/rbac/kubeadm_bootstrap_role.yaml`, `config/rbac/kubeadm_bootstrap_role_binding.yaml` and their lines in `config/rbac/kustomization.yaml`) as a role that the kubeadm bootstrap provider aggregates, without a binding of the provider's own.
  The access stays: [`docs/decisions/kubeadm-bootstrap-grant.md`](docs/decisions/kubeadm-bootstrap-grant.md) says why the provider needs it.
  The binding is the workaround: it grants `get` to the user `system:serviceaccount:${LODIA_KUBEADM_BOOTSTRAP_SA_NAMESPACE}:${LODIA_KUBEADM_BOOTSTRAP_SA_NAME}` because that provider's ClusterRole [aggregates no role](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/bootstrap/kubeadm/config/rbac/kustomization.yaml#L1-L6), and clusterctl [sets](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/repository/components.go#L350-L362) the namespace of every namespaced subject to the provider's own, so a ServiceAccount subject would name an account that does not exist.
  Undo the binding and the two variables, in the manifests, in `docs/install.md` and in `docs/decisions/kubeadm-bootstrap-grant.md`, once the kubeadm bootstrap provider aggregates a role for reading control planes, and label the ClusterRole as that role selects.
  clusterctl deletes a `ClusterRole` or `ClusterRoleBinding` of a provider only when its name starts with the provider's namespace and a dash ([delete](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/components.go#L133-L215)), which none of the five ClusterRoles and ClusterRoleBindings of the render does, so all five stay in every management cluster that clusterctl upgrades and its upgrade merge-patches them, and a binding whose `roleRef` changes fails it.
  The binding that the render drops, `cluster-api-provider-lodia-capi-kubeadm-bootstrap-lodia-controlplane`, stays too: say in the release notes that it stays in every management cluster that clusterctl upgrades, and is to be deleted by hand.
  The comparison of `make verify` fails on a render that drops it, since clusterctl would leave it behind, so that change adds an allowance for it to `test/components/upgrade.go`, with the release note.
- Ask for the provider's place in clusterctl's built-in list ([the contract's rules for names](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/clusterctl.md?plain=1#L34-L82)), once Lodia has its first stable release and the provider has `v0.1.0`.
  The issue is the owner's to open, and the name the list takes is settled there; installations under `lodia` keep working through their `providers:` entry, and `clusterctl delete` and `init` align them with the list.
  A name other than `lodia` also needs the label in `config/default/kustomization.yaml` changed.
  Then the `providers:` entry and the operator's `fetchConfig.url` in `docs/install.md` go, and the entry in `README.md`.
- Publish `control-plane-components.yaml` and `metadata.yaml` as an OCI artifact for the operator's `fetchConfig.oci` once clusterctl reads OCI ([kubernetes-sigs/cluster-api#13729](https://github.com/kubernetes-sigs/cluster-api/issues/13729), open) or a user needs it.
  Operator users take `fetchConfig.url` to the GitHub release until then.
- Add an e2e that installs the provider through cluster-api-operator, the one test of `spec.manager` as users meet it, when a user reports an install through the operator or when the operator releases a customizer that differs from the copy of v0.30.0's in `cmd/cluster-api-provider-lodia/main_test.go`.
  That test holds the flag names meanwhile.
- Weigh a `RollingOut` condition on the `LodiaControlPlane`, which Cluster API reads into the `Cluster`'s `RollingOut` ([control-plane.md](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/book/src/developer/providers/contracts/control-plane.md?plain=1#L743-L744), [cluster_controller_status.go](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller_status.go#L903-L911)), for a change Lodia's `Progressing` reports as rolling or as stopped.
  Cluster API's status proposal surfaces a blocked operation in that operation's own condition ([proposal](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/docs/proposals/20240916-improve-status-in-CAPI-resources.md?plain=1#L1041-L1043)), while the provider's `Ready` names what stops a change ([status-mirrors-lodia](docs/decisions/status-mirrors-lodia.md)).
- Weigh an admission policy that refuses to delete a `LodiaControlPlane` while its `Cluster` is there and is not being deleted.
  A wrong selector or a prune would then fail with a message, and nothing would have to be [handed over](docs/delete.md#hand-the-controlplane-over).
  It would hold in the first moment of a deletion in the foreground, too, when [only Lodia's policy does](docs/decisions/a-controlplane-is-confirmed-only-for-its-clusters-deletion.md).
  With the `Cluster`s of the namespace as the policy's parameters the provider needs no code for it: [each of them is asked, and one refusal is enough](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/admission/plugin/policy/validating/dispatcher.go#L199-L243).
  Look first at the deletion of a namespace, which deletes its kinds in no fixed order.
- Decide what the provider does once Lodia can hibernate a tenant.
  The API is then down on purpose, while Cluster API reports the `Cluster` as unavailable and a `MachineHealthCheck` replaces every node.

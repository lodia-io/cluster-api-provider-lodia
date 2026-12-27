# The CRD of LodiaControlPlanes is deleted only once confirmed

Decided 2026-12-25.

## Decision

- **An admission policy in the components refuses to delete the CRD `lodiacontrolplanes.controlplane.lodia.io`**, until it has the annotation `lodia.io/deletion-confirmed: "true"`.
  The refusal names the command that writes it.
- Lodia guards the CRD of its `ControlPlane`s in the same way, and with the same annotation ([who-is-trusted](https://github.com/lodia-io/lodia/blob/6f3e243f442a5348d899576a4372ee6a0ff77f6e/docs/decisions/who-is-trusted.md)).
- The CRD of the templates has no guard, since no cluster ends with a template.

## Why

- Deleting a CRD deletes its objects straight from storage, with no admission ([crd_finalizer.go](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiextensions-apiserver/pkg/controller/finalizer/crd_finalizer.go#L182-L184)).
  The policy [on the objects](a-lodiacontrolplane-is-deleted-only-with-its-cluster.md) does not see that.
  So one `kubectl delete -f` on the manifest, or a prune, deletes every `LodiaControlPlane` [alone](a-controlplane-is-confirmed-only-for-its-clusters-deletion.md).
- That cannot be mended object by object: until the last one is gone, the API server [takes no new one](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiextensions-apiserver/pkg/apiserver/customresource_handler.go#L390-L394).
- Only `clusterctl delete --include-crd` looks first whether there are any.
- [Gardener](https://github.com/gardener/gardener/blob/v1.155.4/pkg/resourcemanager/webhook/crddeletionprotection/handler.go#L118-L133) and [SAP Converged Cloud](https://github.com/sapcc/helm-charts/blob/3a0a52eea09a5471bfe17cf244eb83ba9cd18e65/system/validating-admission-policy/templates/protect-crds.yaml) ask for such an annotation before a CRD goes, too.

## Rejected

- **Letting the CRD go without a confirmation once no `LodiaControlPlane` is left:** a policy for a cluster-scoped object can look only into [one namespace, which it names](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/admission/plugin/policy/generic/policy_dispatcher.go#L296-L310).

## Consequences

- The policy stops an accident, not a person who confirms first.
- Whatever deletes the whole manifest deletes the policy, too, so its second try is not refused.
  [Flux](https://github.com/fluxcd/kustomize-controller/blob/v1.10.3/internal/controller/kustomization_controller.go#L1514-L1518) makes that one by itself, so an annotation on the CRD stops its prune.
  Argo CD needs none: it [does not track a CRD](https://github.com/argoproj/argo-cd/blob/v3.6.7/reposerver/repository/repository.go#L1849), and so never deletes one.
- `clusterctl delete` takes both policies away and leaves the CRD.
  `clusterctl upgrade` does the same, and [puts the new ones back](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/cluster/upgrader.go#L468-L482) at once.
- cluster-api-operator [does not list admission policies](https://github.com/kubernetes-sigs/cluster-api-operator/blob/v0.30.0/internal/controller/client_proxy.go#L135-L141), so both stay when the operator deletes the provider.
  A person [takes them away](../install.md#take-the-provider-away) with the CRDs.

## Code

- `config/policies/lodiacontrolplanes_crd.yaml`, held by `internal/controller/policy_test.go`.
- The e2e tries the delete on what clusterctl installed, and again after its upgrade.

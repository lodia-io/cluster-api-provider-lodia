# A LodiaControlPlane is deleted only with its Cluster

Decided 2026-12-25.

## Decision

- **An admission policy in the components refuses to delete a `LodiaControlPlane` while a `Cluster` names it**, unless that `Cluster` or the namespace is being deleted.
  The refusal says which `Cluster` to delete.
- The policy's parameters are the `Cluster`s of the same namespace.
  The API server [holds the delete against each of them](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/admission/plugin/policy/validating/dispatcher.go#L199-L243), and one refusal is enough.
  So the provider needs no code for it, and no rights.
- **It lets [a copy](hosted-control-planes-do-not-move.md) go**, whose annotation `controlplane.lodia.io/uid` names another object.
  A copy has no `ControlPlane`, and its `Cluster` may name the machines of the original, so the refusal must not send anybody to delete that `Cluster`.
- **Nothing else on the object opens the policy.**
  Whoever has to delete one alone deletes the policy's binding first.
- **Its failure policy is `Ignore`.**
  A delete that gets past it [does not end the cluster](a-controlplane-is-confirmed-only-for-its-clusters-deletion.md).

## Why

- A wrong selector or a prune is refused before it does anything.
  Without the policy the cluster goes on running, too, but the deletion cannot be taken back, and a person has to [hand the `ControlPlane` over](../delete.md#hand-the-controlplane-over).
- Nobody needs to delete the object alone: a cluster ends with its `Cluster`.
- Others refuse such a delete as well:
    - Cluster API that of [a `ClusterClass` that a `Cluster` uses](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/webhooks/admission/clusterclass.go#L79-L93);
    - Crossplane that of [whatever a `Usage` names](https://github.com/crossplane/crossplane/blob/v2.5.0/internal/webhook/protection/usage/handler.go#L122-L157);
    - Gardener that of [a `ControlPlane` that nobody confirmed](https://github.com/gardener/gardener/blob/v1.155.4/pkg/resourcemanager/webhook/crddeletionprotection/handler.go#L53-L73);
    - OpenShift's managed service that of [a `HostedControlPlane`](https://github.com/openshift/managed-cluster-validating-webhooks/blob/f7a3a127096d535e44e7b0f09b4f64aa398057ac/pkg/webhooks/hostedcontrolplane/hostedcontrolplane.go#L23-L34), but for a few accounts.

## Rejected

- **An annotation that lets the delete through:** one that stays in Git switches the guard off for good.
- **The failure policy `Fail`:** it [refuses every delete](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/admission/plugin/policy/validating/dispatcher.go#L76-L104) in an API server that has not listed the `Cluster`s yet.
  One that starts once Cluster API's CRDs are gone never does, and there a namespace that is being deleted would hang.
- **A list of accounts that may delete it**, as OpenShift has one: where Cluster API runs under another account, no cluster could be deleted.

## Consequences

- A tool that deletes both objects at once may be refused the `LodiaControlPlane`.
  Cluster API then deletes it with the `Cluster`.
  If the policy has not seen that the `Cluster` is being deleted, it refuses Cluster API, too, which [tries again](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/cluster/cluster_controller.go#L443-L456).
- A tool that deletes the `LodiaControlPlane` first, and waits until it is gone, gets no further: delete the `Cluster` yourself.
- Argo CD deletes the `Cluster` alone, since it [leaves out what has an owner](https://github.com/argoproj/argo-cd/blob/v3.6.7/gitops-engine/pkg/cache/cluster.go#L1602-L1607), and Cluster API makes the `Cluster` the owner of the `LodiaControlPlane`.
  So one that leaves Git runs on, and the Application says `Synced`.
- The policy does not see [a deletion of the CRD](the-crd-is-deleted-only-once-confirmed.md), and `clusterctl upgrade` takes it away for a moment.
- Whoever installs the components needs [`get`](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/registry/admissionregistration/validatingadmissionpolicy/authz.go#L85-L103) and [`list`](https://github.com/kubernetes/kubernetes/blob/v1.37.3/pkg/registry/admissionregistration/validatingadmissionpolicybinding/authz.go#L99-L134) on the `Cluster`s of all namespaces.
- Each API server [watches every `Cluster`](https://github.com/kubernetes/kubernetes/blob/v1.37.3/staging/src/k8s.io/apiserver/pkg/admission/plugin/policy/generic/policy_source.go#L418-L448) for it, and keeps them in memory.

## Code

- `config/policies/lodiacontrolplanes.yaml`, held by `internal/controller/policy_test.go`.
- The e2e tries the delete on what clusterctl installed, and again after its upgrade.
  It takes the binding away to delete an object alone, and deletes a `Cluster` under the policy.

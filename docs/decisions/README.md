# Decisions

Why the provider is built the way it is, for those who work on it.
What it does is in [the docs](../README.md).

Each file holds one decision as it stands now: what was decided, why, what was rejected, what follows, and where the code is.
A change of mind changes the file, and git keeps the old text.

## The API

- [one-lodia-controlplane-per-cluster](one-lodia-controlplane-per-cluster.md) — a `LodiaControlPlane` owns one `ControlPlane`, named after the `Cluster`, and no Machines.
- [status-mirrors-lodia](status-mirrors-lodia.md) — which of Lodia's conditions each of the provider's takes, and why there are no replica counts.
- [rolling-out-lasts-until-a-change-is-over](rolling-out-lasts-until-a-change-is-over.md) — `RollingOut` is Lodia's `Progressing`, and stays true when a change stops.
- [cluster-api-gets-a-credential-of-its-own](cluster-api-gets-a-credential-of-its-own.md) — where `<cluster>-kubeconfig` comes from, and why nobody else uses it.
- [no-admission-webhooks](no-admission-webhooks.md) — the CRD's schema repeats Lodia's rules.

## What the provider does not touch

- [objects-of-another-controller-are-left-alone](objects-of-another-controller-are-left-alone.md) — nothing is adopted, and a lost `ControlPlane` is not made again.
- [hosted-control-planes-do-not-move](hosted-control-planes-do-not-move.md) — `clusterctl move` is blocked, and a copy is refused.
- [the-ca-secret-holds-no-key](the-ca-secret-holds-no-key.md) — why `<cluster>-ca` has no key, and why that needs Cluster API v1.15.0.

## Deletion

- [a-controlplane-is-confirmed-only-for-its-clusters-deletion](a-controlplane-is-confirmed-only-for-its-clusters-deletion.md) — when the provider confirms to Lodia that a control plane may go.
- [deleting-says-what-holds-the-deletion](deleting-says-what-holds-the-deletion.md) — one condition says what a deletion waits for.
- [a-lodiacontrolplane-is-deleted-only-with-its-cluster](a-lodiacontrolplane-is-deleted-only-with-its-cluster.md) — an admission policy refuses to delete one while its `Cluster` lives.
- [the-crd-is-deleted-only-once-confirmed](the-crd-is-deleted-only-once-confirmed.md) — an admission policy guards the CRD, whose delete would take every `LodiaControlPlane`.

## The manager

- [least-privilege-rbac](least-privilege-rbac.md) — what the provider may do, and what these limits do not stop.
- [kubeadm-bootstrap-grant](kubeadm-bootstrap-grant.md) — how the kubeadm bootstrap provider may read a `LodiaControlPlane`.
- [manager-flags-of-kubeadm-control-plane](manager-flags-of-kubeadm-control-plane.md) — the flags are those of Cluster API's own provider.
- [a-pass-that-changes-nothing-sends-no-request](a-pass-that-changes-nothing-sends-no-request.md) — when an object is applied again, and what the cache is trusted with.

## The project

- [project-home](project-home.md) — the repository, the two modules, the API group and the name.
- [releases-through-clusterctl](releases-through-clusterctl.md) — what a release is, and how one is cut.
- [e2e-on-a-named-cluster](e2e-on-a-named-cluster.md) — how the end-to-end tests stay off every other cluster, and end in time.

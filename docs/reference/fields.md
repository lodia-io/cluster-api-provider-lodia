# Fields and names

`kubectl explain lodiacontrolplane.spec` describes every field.
This page says where each one goes.

## The spec

A `LodiaControlPlane` has the fields of [Lodia's `ControlPlane`](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/reference/api.md), with the same rules and the same messages:

| Field | What it sets |
|---|---|
| `version` | the Kubernetes version, as `v1.38.0` |
| `endpoint` | how nodes, people and pods reach the API |
| `highAvailability` | several copies of each part, and three members of etcd |
| `datastoreClassName` | the storage and the backups of etcd |
| `apiServer`, `controllerManager`, `scheduler` | flags, feature gates, resources and more |
| `addons` | kube-proxy, CoreDNS and konnectivity in the cluster |
| `placement` | where the pods run |
| `maintenance` | when Lodia may change something by itself |
| `health` | what happens when most nodes are silent |
| `serviceAccount` | the tokens that the cluster issues |
| `restoreFrom` | the `Backup` to start from |

One field is its own, and you leave it empty: the provider writes the address of the API into `controlPlaneEndpoint`.
One rule is its own, too: once the control plane runs a newer minor version, an edit to [an older one](../upgrade-kubernetes.md#if-it-stops) is refused.

Two of Lodia's fields are missing.
The network comes from the `Cluster`, and `paused` is set [on the `ControlPlane` only](conditions.md#paused).

## The network

| In the `Cluster`, under `spec.clusterNetwork` | In Lodia's `ControlPlane`, under `spec.networking` |
|---|---|
| `services.cidrBlocks` | `serviceCIDRs` |
| `pods.cidrBlocks` | `podCIDRs` |
| `serviceDomain` | `clusterDomain`, `cluster.local` if empty |
| `apiServerPort` | nothing: the endpoint decides the port |

Only Lodia's API server can check what depends on these.
So the following is not refused when you apply it, but reported later as [`Refused`](conditions.md#ready):

- a missing range, a third one, or two of one IP family;
- a service range and a pod range that overlap;
- a first service range of fewer than 16 addresses, or an IPv6 service range larger than a /64;
- a `serviceDomain` that is not a DNS name in lowercase;
- a change of any of these, which you take back;
- a range that is not written with its first address;
- pod ranges that do not fit the size of a node's share, `node-cidr-mask-size`;
- an address in `endpoint` or `apiServer.advertiseAddress` that lies inside a range, or is of another IP family;
- an IPv6 service range without `apiServer.advertiseAddress`, unless the endpoint is `nodePort` or a load balancer with an IP address as `host`;
- a JWT issuer that equals the cluster's default one;
- a zone in `addons.coreDNS.forwardZones` that is the `serviceDomain` or lies under it;
- an upstream there that is the cluster's own DNS, the tenth address of the first service range.

So is a `Cluster`'s name that Lodia does not take, and, while an upgrade runs, [an older minor version](../upgrade-kubernetes.md#if-it-stops) that it no longer goes back to.

A new cluster with a wrong `host`, `advertiseAddress` or name has to be deleted and created anew, since these cannot change.
Nothing is lost, since no control plane was made.

## A template

A [`LodiaControlPlaneTemplate`](../cluster-class.md) has the same fields but for `version`, `controlPlaneEndpoint` and `restoreFrom`.

## What the provider makes

In the namespace of the `Cluster`, and named after it:

| Object | What it is |
|---|---|
| `ControlPlane` `<cluster>` | the control plane, which Lodia runs |
| `ComponentCredential` `<cluster>.cluster-api` | full access to the cluster, [for Cluster API alone](../decisions/cluster-api-gets-a-credential-of-its-own.md) |
| Secret `<cluster>-kubeconfig`, key `value` | the kubeconfig of that credential: a copy of `value` in Lodia's `<cluster>.cluster-api.kubeconfig` |
| Secret `<cluster>-ca`, key `tls.crt` | the CA of the API, the old one and the new while it is rotated, without a key: a copy of `ca.crt` in Lodia's `<cluster>.cluster-api.kubeconfig` |

It puts back every field that it sets, so change the `LodiaControlPlane` and not these.
Labels and annotations of your own stay.

Two clusters of one namespace can claim the same Secret.
Beside a cluster `a`, name no other one `a-client`, `a-etcd`, `a-front-proxy`, `a-tunnel`, `a-konnectivity`, `a-controller-manager`, `a-scheduler` or `a-lodia`.
Both would want the same Secret, as `a-etcd-ca`.

## Names that you may meet

| Name | On | What it does |
|---|---|---|
| `controlplane.lodia.io/lodiacontrolplane` | a `LodiaControlPlane` | the finalizer that holds it until the `ControlPlane` is gone, or, once the `Cluster` is gone, until the `ControlPlane` is confirmed for deletion |
| `controlplane.lodia.io/uid` | a `LodiaControlPlane` | its own UID, by which [a copy](../move.md#a-copy-is-refused) is known |
| `clusterctl.cluster.x-k8s.io/block-move` | a `LodiaControlPlane` | holds [`clusterctl move`](../move.md) back |
| `lodia.io/deletion-confirmed` | a `ControlPlane` | lets Lodia [delete it](../delete.md) |
| `lodia.io/deletion-confirmed` | the CRD of `LodiaControlPlane`s | lets a person [delete it](../install.md#take-the-provider-away) |
| `cluster.x-k8s.io/cluster-name` | all that the provider makes | the `Cluster` it belongs to |

## In Go

The types are a module of their own, without controller-runtime and without Cluster API's controllers:

```sh
go get go.lodia.io/cluster-api-provider-lodia/api@v0.1.0-alpha.11
```

The package `v1alpha1` has the types, and `crds` has both CRDs as `crds.FS`.

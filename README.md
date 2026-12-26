# cluster-api-provider-lodia

The [Cluster API](https://cluster-api.sigs.k8s.io/) control plane provider for [Lodia](https://github.com/lodia-io/lodia): hosted Kubernetes control planes, as pods on a management cluster, one `ControlPlane` object per tenant cluster.
You write a `Cluster` and a `LodiaControlPlane`, and the provider makes Lodia's `ControlPlane` from the two and reports its state to Cluster API.
Workers join through Cluster API's kubeadm bootstrap provider.

**Status: pre-releases, `v0.1.0-alpha.N`, until Lodia has a stable release and the provider is built on it, and then `v0.1.0`.**

## Install

[Install Lodia](https://docs.lodia.io/install/) first, at the release that [Install](docs/install.md) names.
Then name the provider in clusterctl's configuration file:

```yaml
providers:
- name: lodia
  url: https://github.com/lodia-io/cluster-api-provider-lodia/releases/latest/control-plane-components.yaml
  type: ControlPlaneProvider
```

```sh
clusterctl init --control-plane lodia --infrastructure <yours> --wait-providers
```

[Install](docs/install.md) also says which Cluster API the provider needs, how to pin a version, and how to install with cluster-api-operator.

## A cluster

```yaml
apiVersion: cluster.x-k8s.io/v1beta2
kind: Cluster
metadata:
  name: demo
  namespace: demo
spec:
  clusterNetwork:
    services:
      cidrBlocks: [10.96.0.0/16]
    pods:
      cidrBlocks: [10.244.0.0/16]
  controlPlaneRef:
    apiGroup: controlplane.lodia.io
    kind: LodiaControlPlane
    name: demo
---
apiVersion: controlplane.lodia.io/v1alpha1
kind: LodiaControlPlane
metadata:
  name: demo
  namespace: demo
spec:
  version: v1.38.0
  endpoint:
    nodePort: {}
```

[Create a cluster](docs/create.md) goes on from here, to workers that have joined.
[Try it on kind](docs/try-on-kind.md) has all of it on one machine, in a few minutes.

## More

- [The docs](docs/README.md): install, create, upgrade, delete and repair.
- [Decisions](docs/decisions/README.md): why it is built this way.
- [Contributing](CONTRIBUTING.md): how to build, test and release it.
- [Security](SECURITY.md): how to report a vulnerability.

Licensed under the [Apache License 2.0](LICENSE).

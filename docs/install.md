# Install the provider

The management cluster needs two things:

- **Lodia v0.1.0-alpha.9**, the release that the provider's v0.1.0-alpha.11 is built and tested with: [install it](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/install/README.md) before the provider.
- **Cluster API v1.15.0 or later**, with its kubeadm bootstrap provider.
  With an older one [no worker joins](decisions/the-ca-secret-holds-no-key.md).
  If it is not there yet, the steps below install it.

## With clusterctl

Name the provider in [clusterctl's configuration file](https://cluster-api.sigs.k8s.io/reference/clusterctl/configuration), on every machine that installs or upgrades it:

```yaml
providers:
- name: lodia
  url: https://github.com/lodia-io/cluster-api-provider-lodia/releases/latest/control-plane-components.yaml
  type: ControlPlaneProvider
```

Keep the name `lodia`, since the manifests carry it in their labels.
Then install it, with Cluster API if it is missing, and your infrastructure provider:

```sh
clusterctl init --control-plane lodia --infrastructure <yours> --wait-providers
```

This takes the newest release, and ends once everything runs.
`--control-plane lodia:v0.1.0-alpha.11` takes the one that you name.

Next, [create a cluster](create.md).

## A build of `main`

Each change is also published once it is merged and tested, so you can try it before its release.
If you have Lodia already, read [how to upgrade it](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/install/upgrade.md) first.
With Cluster API already there, install the Lodia that `main` is tested with, then the provider's newest build:

```sh
helm upgrade --install lodia oci://ghcr.io/lodia-io/charts-dev/lodia \
  --version 0.0.0-20261227131529-34851dfbc904 \
  -n lodia-system --create-namespace --wait
clusterctl generate yaml \
  --from https://raw.githubusercontent.com/lodia-io/cluster-api-provider-lodia/builds/control-plane-components.yaml |
  kubectl apply --server-side --force-conflicts -f -
```

The second command takes the newest build, also over a release that clusterctl installed.
To stay with a build, keep its file, or take it from [the branch's history](https://github.com/lodia-io/cluster-api-provider-lodia/commits/builds).

Use these builds for trying things out only.
They get no fixes, `clusterctl upgrade` does not see them, and the next release may not take over the clusters that they made.

## Variables

clusterctl reads them from the environment, or else from its configuration file:

| Variable | Default | What it sets |
|---|---|---|
| `LODIA_KUBEADM_BOOTSTRAP_SA_NAMESPACE` | `capi-kubeadm-bootstrap-system` | the namespace of the kubeadm bootstrap provider's ServiceAccount |
| `LODIA_KUBEADM_BOOTSTRAP_SA_NAME` | `capi-kubeadm-bootstrap-manager` | the name of that ServiceAccount |
| `CAPI_DIAGNOSTICS_ADDRESS` | `:8443` | where the manager serves [metrics](reference/manager.md#metrics-and-diagnostics) |
| `CAPI_INSECURE_DIAGNOSTICS` | `false` | whether it serves them without TLS and authentication |

The first two let the kubeadm bootstrap provider read a `LodiaControlPlane`.
Set them only if you installed that provider under other names.

clusterctl does not remember the values: an upgrade without them goes back to the defaults.
So keep them in the configuration file, as keys at its top level.

## From a mirror

The manifest names the image by digest, so the mirror has to hold the very same image.
In clusterctl's configuration file:

```yaml
images:
  control-plane-lodia:
    repository: registry.example.com/lodia-io
```

A `tag` there does not change what is pulled, because the digest stays.

## With cluster-api-operator

Create the namespaces of these objects, then install Cluster API first:

```yaml
apiVersion: operator.cluster.x-k8s.io/v1alpha2
kind: CoreProvider
metadata:
  name: cluster-api
  namespace: capi-system
---
apiVersion: operator.cluster.x-k8s.io/v1alpha2
kind: BootstrapProvider
metadata:
  name: kubeadm
  namespace: capi-kubeadm-bootstrap-system
```

Then the provider:

```yaml
apiVersion: operator.cluster.x-k8s.io/v1alpha2
kind: ControlPlaneProvider
metadata:
  name: lodia
  namespace: cluster-api-provider-lodia-system
spec:
  version: v0.1.0-alpha.11
  fetchConfig:
    url: https://github.com/lodia-io/cluster-api-provider-lodia/releases/latest/control-plane-components.yaml
```

Write the `url` in full, down to the file.
The shorter form in the operator's own docs [is refused](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/repository/repository_github.go#L212-L225).

To set [variables](#variables), put them in a Secret in the provider's namespace and name it in `spec.configSecret.name`.
To change them later, make a new Secret and name that one.

Not every field of `spec.manager` works: [see which](reference/manager.md#under-cluster-api-operator).

## With neither

`control-plane-components.yaml` still holds clusterctl's variables.
With Cluster API already there, fill them in:

```sh
clusterctl generate yaml --from control-plane-components.yaml | kubectl apply -f -
```

## Take the provider away

`clusterctl delete --control-plane lodia`, or a delete of the `ControlPlaneProvider`, leaves the CRDs and your clusters.
The clusters go on running, but within a week Cluster API loses its access to them, and no deletion of a `Cluster` ends.
Install the provider again, and it goes on.

Never delete its CRDs while there is a cluster: not with `kubectl delete -f` on the whole manifest, nor with a prune.
That [deletes every `LodiaControlPlane` alone](delete.md#never-delete-a-lodiacontrolplane-alone), all at once.
A policy of the provider refuses it until you confirm.
But the manifest holds the policy too, so a second try passes.
Flux and Argo CD leave the CRD of the `LodiaControlPlane`s alone.
If the CRD is being deleted all the same, do steps 1 and 2 of [the hand-over](delete.md#hand-the-controlplane-over) for every cluster, each in its own folder.
Once the CRD is gone, make [what is missing](upgrade.md#see-that-your-clusters-are-guarded) again, and go on with step 3.
`clusterctl init` [does not](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/cmd/clusterctl/client/init.go#L329-L338) bring it back.

To take everything away, delete the `Cluster`s first, then the templates, and never a `LodiaControlPlane` itself.
Once none is left, confirm that the CRD may go:

```sh
kubectl get lodiacontrolplanes,lodiacontrolplanetemplates --all-namespaces
kubectl annotate crd lodiacontrolplanes.controlplane.lodia.io lodia.io/deletion-confirmed=true
```

Then take the provider away as you installed it:

- **With clusterctl:** `clusterctl delete --control-plane lodia --include-crd`.
- **With cluster-api-operator:** delete the `ControlPlaneProvider`.
- **With neither:** `kubectl delete -f` on the manifest.

Both tools leave the provider's namespace, its ClusterRoles and their bindings.
The operator also leaves the CRDs and the policies.
One of the roles may read and write every Secret, so delete what is left:

```sh
kubectl delete -l cluster.x-k8s.io/provider=control-plane-lodia \
  crd,validatingadmissionpolicy,validatingadmissionpolicybinding,clusterrole,clusterrolebinding
kubectl delete namespace cluster-api-provider-lodia-system
```

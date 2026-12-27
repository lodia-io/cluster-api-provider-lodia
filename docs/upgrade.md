# Upgrade the provider

A release of the provider belongs to one release of Lodia, and [Install](install.md) names it.
[Bring Lodia to that release](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/install/upgrade.md) first, and Cluster API to the version named there.

Your clusters go on running meanwhile.

## With clusterctl

```sh
clusterctl upgrade apply --control-plane lodia:v0.1.0-alpha.11
```

Name the version: `clusterctl upgrade plan` never offers a pre-release.

If you changed [variables](install.md#variables), give them again, or clusterctl goes back to the defaults.

To upgrade Cluster API itself:

```sh
clusterctl upgrade apply --core cluster-api:v1.15.0 --bootstrap kubeadm:v1.15.0
```

This works from v1.12 or later: Cluster API [skips three minor versions at most](https://cluster-api.sigs.k8s.io/reference/versions#skip-upgrades).

If the kubeadm control plane provider runs there too, add `--control-plane kubeadm:v1.15.0`: it needs a bootstrap provider of its own version.

## With cluster-api-operator

Set `spec.version` of the `ControlPlaneProvider`.
For Cluster API, set it on the `CoreProvider`, the `BootstrapProvider` and, if you have one, the kubeadm `ControlPlaneProvider`.

## See that it worked

This prints the image that runs, with the release in its tag:

```sh
kubectl -n cluster-api-provider-lodia-system get deployments \
  -o jsonpath='{.items[*].spec.template.spec.containers[*].image}{"\n"}'
```

The new manager starts to work about a minute after its pod does, when the old one's lease has run out.
Until then nothing that you change in a `LodiaControlPlane` reaches Lodia.

## See that your clusters are guarded

Two admission policies refuse to delete [a `LodiaControlPlane` alone](delete.md#never-delete-a-lodiacontrolplane-alone) and [the CRD](install.md#take-the-provider-away).
This prints both, each with its binding:

```sh
kubectl get validatingadmissionpolicy,validatingadmissionpolicybinding \
  -l cluster.x-k8s.io/provider=control-plane-lodia
```

If one of the four or a CRD is missing, make it again from the release that runs:

```sh
clusterctl generate provider --control-plane lodia:<release> | kubectl create -f -
```

For what is there already, this fails and changes nothing.
clusterctl needs [its configuration file](install.md#with-clusterctl) for that, also where you installed the provider in another way.

## When it fails

- **`failed to get configuration for the ControlPlaneProvider with name lodia`:** clusterctl reads the repository of every provider on the management cluster.
  So the machine that runs it needs [the `providers:` entry](install.md#with-clusterctl).
- **It fails although the entry is there:** a release may be on its way.
  Its tag shows a few minutes before its files do, so try again later.

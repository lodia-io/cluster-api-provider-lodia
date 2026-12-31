# Rotate the cluster CA

Whoever has the key of a cluster's CA can pass for its API server, and run commands in every pod.
If that key has leaked, let Lodia make a new CA, and then replace every worker.

[Lodia's guide](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/rotate-cluster-ca.md#after-the-rotation) says what else to replace, such as people's kubeconfigs.
This page is about what Cluster API holds.

## 1. Make a new CA

Save this as `demo-cluster-ca.yaml`:

```yaml
apiVersion: lodia.io/v1alpha1
kind: CredentialRotation
metadata:
  name: demo-cluster-ca
  namespace: demo
spec:
  controlPlaneRef: {name: demo}
  credential: ClusterCA
  requestedBy: alice
```

`controlPlaneRef` is Lodia's `ControlPlane`, which has the `Cluster`'s name.
`requestedBy` is your own username, as `kubectl auth whoami` shows it.
The next rotation needs an object of another name.

```sh
kubectl create -f demo-cluster-ca.yaml
```

It takes some 20 minutes, and nobody is cut off.
Workers that join meanwhile know both CAs, and the Secrets `demo-ca` and `demo-kubeconfig` follow by themselves.
Go on once it is over:

```sh
kubectl wait -f demo-cluster-ca.yaml --for=condition=Ready --timeout=1h
```

## 2. Give Cluster API a new token

The connection that Cluster API has open still trusts the old CA.
It ends with its token:

```sh
kubectl -n demo delete componentcredential demo.cluster-api
```

The provider makes a new one at once, and Cluster API connects again by itself.

A copy that somebody took of `demo-kubeconfig`, as with `clusterctl get kubeconfig`, has to be taken again.

## 3. Replace every worker

For each MachineDeployment:

```sh
end=$(kubectl get -f demo-cluster-ca.yaml -o jsonpath='{.status.completionTime}')
echo "$end"
kubectl -n demo patch machinedeployment demo-workers --type merge \
  -p '{"spec":{"rollout":{"after":"'"$end"'"}}}'
```

Cluster API then replaces all its machines, by the MachineDeployment's own strategy.
Before the rotation is over there is no such time, and the edit is refused.

It is done once every Machine was made after that time and is `Running`:

```sh
kubectl -n demo get machines -l cluster.x-k8s.io/cluster-name=demo \
  -o custom-columns=NAME:.metadata.name,MADE:.metadata.creationTimestamp,PHASE:.status.phase
```

If an older one stays, delete that Machine.
This happens where the strategy is `OnDelete`, or where nothing owns it: then make the new one yourself.
Those of a MachinePool [need something else first](#a-machinepool).

### With a ClusterClass

A time in the `Cluster` wins over one in its MachineDeployments.
So write the printed time there, for each entry of `machineDeployments`:

```yaml
spec:
  topology:
    workers:
      machineDeployments:
      - class: default-worker
        name: md-0
        rollout:
          after: "2026-12-31T12:00:00Z"
```

### A MachinePool

Its instances share one `KubeadmConfig`, which goes on naming the old CA, and new instances join nothing with it.
So before you delete any of them:

1. Copy that `KubeadmConfig` under another name, with its labels and without `spec.joinConfiguration.discovery`, where Cluster API wrote the old CA.
2. Name the copy in `spec.template.spec.bootstrap.configRef` of the MachinePool.
3. Once `spec.template.spec.bootstrap.dataSecretName` of the MachinePool is the copy's name, replace the instances as your infrastructure provider does it.

## If nothing leaked

Skip step 2, and leave the workers that have joined.
One that is left so through four rotations is [cut off by the fifth](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/rotate-cluster-ca.md#after-several-rotations).
Only these join nothing any more:

- new instances of a MachinePool: give it another `KubeadmConfig`, as above;
- a Machine from before the rotation whose machine starts only after it: delete that Machine.

## If the key is lost

Then replace the workers before the rotation is over, since it cuts off those that are left.
[Lodia's guide](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/rotate-cluster-ca.md#when-the-key-is-lost) says from when.

- To replace them, take step 3 once `Ready` says `Prepared`, and set `end` to the time before which its message says the nodes joined.
- What the guide sets in the `ControlPlane`, set in the `LodiaControlPlane`.

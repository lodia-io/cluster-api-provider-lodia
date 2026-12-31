# Create a cluster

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

Take a `version` that [your release of Lodia runs](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/reference/versions.md).
The rest of `spec` is that of Lodia's `ControlPlane`, under the same names: see [Fields](reference/fields.md#the-spec).
To let an infrastructure provider make the machines, add its object as `infrastructureRef`.
That object needs [the address of the API](#write-the-address-into-the-infrastructures-object), too.
Without such an object the cluster works, but Cluster API [never calls](reference/contract.md#what-happens-in-order) the `Cluster` `Available`.

Apply it and wait:

```sh
kubectl create namespace demo
kubectl apply -f demo.yaml
kubectl -n demo wait cluster/demo --for=condition=ControlPlaneInitialized --timeout=10m
```

If that takes longer, [the conditions](troubleshooting.md) say why.

Then [ask Lodia for a kubeconfig](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/access.md#a-kubeconfig-for-an-hour) for the cluster `demo` in the namespace `demo`, and install a network plugin.

`clusterctl get kubeconfig` is not for people: it prints the one of Cluster API itself, which works only inside the management cluster.
Something else that needs access from there, such as an autoscaler, gets [a credential of its own](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/access.md#for-a-component).

## Decide before you create it

These cannot change later:

- **The name.**
  It has at most 32 characters, only `a-z`, `0-9` and `-`, and starts with a letter.
- **The network.**
  `services` and `pods` are both required and must not overlap, and each range is written with its first address: `10.96.0.0/16`, not `10.96.0.1/16`.
- **[The kind of endpoint](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/install/endpoints.md)** and its names.
  Its port is Lodia's choice, and `clusterNetwork.apiServerPort` is ignored.
- `datastoreClassName`, `highAvailability.failureTolerance` once it is set, `restoreFrom` but for its `release`, and `certSANs` and `advertiseAddress` of `apiServer`.
  These refuse the change with a message.
  To change `failureTolerance`, take `highAvailability` away, which stops the API for about 20 seconds, and then add it with the other value.

## Choose an address that stays

Cluster API takes the address of the API into the `Cluster` only once.
If the address changes after that, new nodes still get the old one.

- Behind a load balancer, [name both addresses yourself](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/install/addresses.md), in `endpoint.loadBalancer.host` and `endpoint.loadBalancer.konnectivity.host`.
- `nodePort` gives the address of one node, and goes with that node.
  Use it only to try things out.

## Write the address into the infrastructure's object

If the `Cluster` has an `infrastructureRef`, write the address of the API into that object when you create it:

```yaml
spec:
  controlPlaneEndpoint:
    host: 203.0.113.40
    port: 443
```

- Behind a load balancer it is `endpoint.loadBalancer.host`, with port 443.
- Behind a Gateway it is `endpoint.gateway.hostnames.apiServer`, with the port of the listener.
- Cluster API's Docker provider makes one up where its object has none: [Try it on kind](try-on-kind.md#4-a-cluster-with-a-worker) keeps it from that.
- A `nodePort`, or a load balancer without a `host`, has none beforehand.
  Take it from `spec.controlPlaneEndpoint` of the `LodiaControlPlane` once it is there.
  If the infrastructure's object still has no endpoint, write it there.
  If its provider has made one up, the `Cluster` may have taken that: [put it right there](troubleshooting.md#new-nodes-call-the-wrong-address).

Without it an infrastructure provider may make up an address or wait for one, and the `Cluster` takes the first that it gets.
If that is not the address of the API, `Ready` of the `LodiaControlPlane` says [`EndpointMismatch`](reference/conditions.md#ready).

## Add workers

```yaml
apiVersion: bootstrap.cluster.x-k8s.io/v1beta2
kind: KubeadmConfigTemplate
metadata:
  name: demo-workers
  namespace: demo
spec:
  template:
    spec:
      joinConfiguration:
        nodeRegistration:
          kubeletExtraArgs:
          - name: node-labels
            value: example.com/pool=workers
---
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  name: demo-workers
  namespace: demo
spec:
  clusterName: demo
  replicas: 3
  selector: {}
  template:
    spec:
      clusterName: demo
      version: v1.38.0
      bootstrap:
        configRef:
          apiGroup: bootstrap.cluster.x-k8s.io
          kind: KubeadmConfigTemplate
          name: demo-workers
      infrastructureRef:
        apiGroup: infrastructure.cluster.x-k8s.io
        kind: YourMachineTemplate
        name: demo-workers
```

Their minor version has to be the control plane's, or Cluster API makes no machine.

## Replace broken workers

When the link to the control plane breaks, every node looks broken at once.
Lodia [keeps them from being marked](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/concepts/silent-nodes.md), but that can be turned off, or come too late.
A `MachineHealthCheck` without a limit would then replace every machine.
Give it one below the share at which Lodia steps in, which is 60%:

```yaml
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineHealthCheck
metadata:
  name: demo-workers
  namespace: demo
spec:
  clusterName: demo
  selector:
    matchLabels:
      cluster.x-k8s.io/deployment-name: demo-workers
  checks:
    unhealthyNodeConditions:
    - type: Ready
      status: Unknown
      timeoutSeconds: 300
  remediation:
    triggerIf:
      unhealthyLessThanOrEqualTo: 50%
```

The `Cluster` needs an `infrastructureRef` for this: without one, Cluster API [checks no machine](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/reconcilers/machinehealthcheck/machinehealthcheck_targets.go#L105-L110).

# Try it on kind

In a few minutes, on one machine with Docker: a cluster made through Cluster API, with a worker that is a container.
Nothing here is for production.

You need Docker with about 3 GiB of memory to spare, [kind](https://kind.sigs.k8s.io/) v0.32 or later, [`clusterctl`](https://cluster-api.sigs.k8s.io/user/quick-start#install-clusterctl) v1.15.0 or later, `kubectl`, `helm` and `openssl`.

## 1. A management cluster

In `kind.yaml`:

```yaml
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
- role: control-plane
  extraMounts:
  - hostPath: /var/run/docker.sock
    containerPath: /var/run/docker.sock
```

```sh
kind create cluster --name lodia --config kind.yaml --kubeconfig lodia.kubeconfig
export KUBECONFIG=$PWD/lodia.kubeconfig
```

Every command below goes by `KUBECONFIG`: set it again in a new shell, or they act on the cluster that your own kubeconfig points at.

Through that socket Cluster API makes the workers, and whatever runs in this cluster can use your Docker.

## 2. Lodia

Do [step 2 of Lodia's own first page](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/getting-started.md#2-lodia), the install and the `DatastoreClass`.

## 3. Cluster API and the provider

In `clusterctl.yaml`:

```yaml
providers:
- name: lodia
  url: https://github.com/lodia-io/cluster-api-provider-lodia/releases/latest/control-plane-components.yaml
  type: ControlPlaneProvider
```

```sh
clusterctl init --config clusterctl.yaml \
  --control-plane lodia --infrastructure docker --wait-providers
```

## 4. A cluster with a worker

In `demo.yaml`:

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
  infrastructureRef:
    apiGroup: infrastructure.cluster.x-k8s.io
    kind: DevCluster
    name: demo
---
apiVersion: controlplane.lodia.io/v1alpha1
kind: LodiaControlPlane
metadata:
  name: demo
  namespace: demo
spec:
  version: v1.37.0
  endpoint:
    nodePort: {}
  addons:
    kubeProxy:
      conntrack:
        maxPerCore: 0
---
apiVersion: infrastructure.cluster.x-k8s.io/v1beta2
kind: DevCluster
metadata:
  name: demo
  namespace: demo
  annotations:
    cluster.x-k8s.io/managed-by: lodia
spec:
  backend:
    docker: {}
---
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
apiVersion: infrastructure.cluster.x-k8s.io/v1beta2
kind: DevMachineTemplate
metadata:
  name: demo-workers
  namespace: demo
spec:
  template:
    spec:
      backend:
        docker: {}
---
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  name: demo-workers
  namespace: demo
spec:
  clusterName: demo
  replicas: 1
  selector: {}
  template:
    spec:
      clusterName: demo
      version: v1.37.0
      bootstrap:
        configRef:
          apiGroup: bootstrap.cluster.x-k8s.io
          kind: KubeadmConfigTemplate
          name: demo-workers
      infrastructureRef:
        apiGroup: infrastructure.cluster.x-k8s.io
        kind: DevMachineTemplate
        name: demo-workers
```

```sh
kubectl create namespace demo
kubectl apply -f demo.yaml
kubectl -n demo patch devcluster demo --subresource=status --type merge \
  -p '{"status":{"initialization":{"provisioned":true}}}'
kubectl -n demo wait cluster/demo --for=condition=ControlPlaneInitialized --timeout=10m
```

Three things are here only because the workers are containers:

- **`managed-by` and the patch.**
  Without them the Docker provider starts a load balancer of its own, and the workers call that instead of Lodia's API server.
- **`maxPerCore: 0`.**
  Without it `kube-proxy` does not start in a container.
- **`v1.37.0`.**
  A version needs [an image of kind's node](https://hub.docker.com/r/kindest/node/tags).

## 5. A network plugin

The worker is `Ready` once it has one.
Get `demo.kubeconfig` by [step 4 of Lodia's page](https://github.com/lodia-io/lodia/blob/34851dfbc904c6627ff89f469aaf8c52ae8bc105/docs/getting-started.md#4-talk-to-it), then install the plugin that kind itself uses:

```sh
docker exec lodia-control-plane cat /kind/manifests/default-cni.yaml |
  sed 's|{{ .PodSubnet }}|10.244.0.0/16|' |
  docker run --rm -i --network kind -v "$PWD:/w" registry.k8s.io/kubectl:v1.37.0 \
    --kubeconfig /w/demo.kubeconfig apply -f -
kubectl -n demo wait machinedeployment/demo-workers --for=condition=Available --timeout=5m
docker run --rm --network kind -v "$PWD:/w" registry.k8s.io/kubectl:v1.37.0 \
  --kubeconfig /w/demo.kubeconfig get nodes
```

`kubectl` runs in a container here because a Mac or Windows host does not reach Docker's network `kind`.

## 6. Clean up

The `Cluster` goes first, or its worker stays behind as a container:

```sh
kubectl -n demo delete cluster demo
kind delete cluster --name lodia --kubeconfig lodia.kubeconfig
```

If a worker did stay, `kind delete cluster --name demo` removes it.

Next, [install the provider](install.md) on a real management cluster, and [create a cluster](create.md) there.

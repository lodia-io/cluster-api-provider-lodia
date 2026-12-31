# Troubleshooting

Start with the conditions of the `LodiaControlPlane`:

```sh
kubectl -n demo get lodiacontrolplane demo -o jsonpath=\
'{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

If `Ready` is not true, its message names the cause, and [Conditions](reference/conditions.md) says what to do.

## There are no conditions

The provider has not touched the object.

- An unpaused `Cluster` has to name it in `spec.controlPlaneRef`, with the group `controlplane.lodia.io`.
- The manager has to run:

    ```sh
    kubectl -n cluster-api-provider-lodia-system get pods
    kubectl -n cluster-api-provider-lodia-system logs deployment/cluster-api-provider-lodia-controller-manager
    ```

- If the pod restarts right after its start under cluster-api-operator, a field of `spec.manager` [does not work](reference/manager.md#under-cluster-api-operator).
- If the manager has a [`--watch-filter`](reference/manager.md#only-some-clusters), the `Cluster` and the `LodiaControlPlane` both need its label.

## No worker joins

Ask the MachineDeployment first, then the Machine:

```sh
kubectl -n demo get machinedeployments,machines
kubectl -n demo describe machineset,machine
```

| What you see | Why, and what to do |
|---|---|
| no Machine, and `is provisioning`, `is upgrading`, `pending version upgrade` or `waiting for version` | The cluster is being made or upgraded. This ends by itself unless `Ready`, or `TopologyReconciled` of the `Cluster`, names a cause. |
| no Machine, and `version skew policy` | The workers have another minor version. Unless `Ready` says [`Refused`](upgrade-kubernetes.md#if-it-stops), [set the control plane's](upgrade-kubernetes.md). |
| a Machine without bootstrap data, and `missing key data` in the log of the kubeadm bootstrap provider | Cluster API is older than [v1.15.0](install.md). |
| the same, and `lodiacontrolplanes` is `forbidden` there | That provider has another ServiceAccount than [the variables](install.md#variables) say. |
| a machine runs, but no Node comes | If `Ready` of the `LodiaControlPlane` says `EndpointMismatch`, [new nodes call the wrong address](#new-nodes-call-the-wrong-address). If the cluster CA was [rotated](rotate-cluster-ca.md#if-nothing-leaked) meanwhile, delete the Machine. Otherwise log in and read `journalctl -u kubelet`. If you approve kubelet certificates [yourself](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/operate/kubelet-certificates.md), see that the approver works. |

## New nodes call the wrong address

`Ready` says `EndpointMismatch`, and names the address that the `Cluster` has and the one at which the API answers.
Cluster API takes an address into the `Cluster` [only once](create.md#choose-an-address-that-stays), so this does not end by itself.

If the address of the API has changed, the nodes that had joined are cut off as well.
This happens when a load balancer is made again, or the node behind a `nodePort` goes.
A load balancer that gets its old address back mends all of it.

Otherwise replace the machines that call the wrong address:

1. Write the right address into the `Cluster`:

    ```sh
    kubectl -n demo patch cluster demo --type merge -p \
    '{"spec":{"controlPlaneEndpoint":{"host":"203.0.113.40","port":443}}}'
    ```

    `Ready` stops saying so at once.
    The infrastructure's object may keep the wrong address, since Cluster API does not read it again.

2. If two or more nodes had joined, let the controller manager go on.
    Lodia [stops it](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/concepts/silent-nodes.md) while most nodes are silent, and without it no machine looks broken and no new node joins:

    ```sh
    kubectl -n demo patch lodiacontrolplane demo --type merge -p \
    '{"spec":{"health":{"holdControllerManager":false}}}'
    ```

3. Delete the machines that are not ready, since each keeps the address that it was made with.
    One that was cut off is shown so after a minute or two:

    ```sh
    kubectl -n demo get machines
    kubectl -n demo delete machine <name>
    ```

    What the old disks held is lost.

    A MachinePool needs [another `KubeadmConfig`](rotate-cluster-ca.md#a-machinepool), without that address under `discovery`, before you replace its instances.

4. If you did step 2, set `holdControllerManager` back to `true` once the new nodes are there.
    Until then the next broken link may move pods that work.

## Ready is true, but the Cluster is not initialized

Cluster API's kubeconfig is not there yet.
The message of its credential says what it waits for:

```sh
kubectl -n demo describe componentcredential demo.cluster-api
```

A cluster [from a `Backup`](move.md#start-from-a-backup) gets its kubeconfig at most a minute after you release it and the old cluster is gone.

## The cluster works, but Cluster API says it does not

Cluster API and its kubeadm bootstrap provider call the Service `<cluster>-kube-apiserver` in the cluster's namespace.
See that pods in `capi-system` and `capi-kubeadm-bootstrap-system` reach it: a NetworkPolicy or a service mesh may stand between them.

## All machines are replaced at once

A `MachineHealthCheck` took a broken network for broken machines: [give it a limit](create.md#replace-broken-workers).

## Cluster API's kubeconfig has leaked

Delete its credential:

```sh
kubectl -n demo delete componentcredential demo.cluster-api
```

The old token is refused within ten seconds, though a watch that it opened goes on.
The provider makes a new credential at once, and Cluster API goes on by itself.
What somebody did with the old one [stays](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/access.md#for-a-component).

For a person's kubeconfig [rotate the cluster's credentials](https://github.com/lodia-io/lodia/blob/876fbcb0c908ce6f0a8154e3b74615125e4aca72/docs/guides/rotate-credentials.md#a-leaked-kubeconfig), and for the key of the cluster CA [the CA](rotate-cluster-ca.md).

## An edit does nothing

- `Ready` says [`Refused`](reference/conditions.md#ready) if the API server did not take it, and `LatestGenerationNotObserved` until Lodia has it, unless something else is wrong.
- `Paused` is true if somebody [paused](reference/conditions.md#paused) the `Cluster`, or tried a [`clusterctl move`](move.md#after-a-move-that-was-refused).
- `Paused` stays false while only Lodia's `ControlPlane` is paused.

# End-to-end tests

A run installs Lodia, Cluster API and the provider on a kind cluster.
There it makes a `Cluster` whose workers are containers of Cluster API's Docker provider, CAPD, and joins them with `kubeadm`.

This page holds what the steps and the messages of the tests do not say.

## What each run proves

CI runs the first three on every pull request and on `main`, each in about 20 minutes.
It runs `e2e-rotation` every night, by hand, and on a pull request that changes that test or [its page](../../docs/rotate-cluster-ca.md).

| `make` | It proves |
|---|---|
| `e2e` | A worker joins through the kubeadm bootstrap provider, with a file that is filled in from the control plane's version, and a pod on it has logs. The two Secrets are Lodia's, without a key, and the tenant knows the kubeconfig's user as Cluster API's own. `clusterctl move` is stopped before it creates anything. |
| | Once the `ComponentCredential` is deleted, Cluster API goes on with a new token, and the old one is refused. |
| | A `LodiaControlPlane` that is deleted alone leaves the cluster running. With the commands of [the guide](../../docs/delete.md#hand-the-controlplane-over) a new one takes its `ControlPlane` over, and no pod of it restarts. |
| | Scaled to two and back, the `Machine` that goes is drained and its Node is deleted. |
| | Each object has the owners and the finalizers that its kind wants, they come back when they are taken away, and after that nothing is written any more. |
| | Deleting the `Cluster` leaves nothing behind, under the guards of Lodia and of the provider. The provider's refuse a delete of its CRD, and of the `LodiaControlPlane` while its `Cluster` lives. |
| `e2e-upgrade` | `clusterctl upgrade apply` takes the last release to this tree's build. The new manager leads, the CRD and the `LodiaControlPlane` are guarded, and the cluster stays as it was: its objects, its `Machine`, and the times at which `Available` last changed. With `upgrade: false` in [`test/pin`](../pin/previous-release.yaml) it installs nothing and is skipped. |
| `e2e-minor` | While Lodia takes a cluster from v1.36.4 to v1.37.0, Cluster API makes no worker of the new version, and `RollingOut` of the `Cluster` is true. Afterwards that worker joins, and the old one is still there. |
| `e2e-rotation` | While Lodia rotates the cluster CA, a worker joins that pins both CAs, and neither a Node nor Cluster API loses the cluster. Afterwards the commands of [the page](../../docs/rotate-cluster-ca.md) give Cluster API a new token and replace every worker, and the new ones trust the new CA alone. |

Each step is named by what it proves: `grep 'Assess(' test/e2e/*_test.go` lists them.

No run installs the provider through cluster-api-operator ([`todo.md`](../../todo.md)), makes a cluster from a ClusterClass, starts one from a `Backup`, or has workers on real infrastructure.

## Run one yourself

You need Linux, Go, a running Docker and Helm.
The tests dial into docker's network `kind`, which [Docker Desktop](https://docs.docker.com/desktop/features/networking/networking-how-tos/#per-container-ip-addressing-is-not-possible) hides from a Mac.

```sh
make e2e
make e2e E2E_CLUSTER=capl-e2e-two    # in a cluster of that name, not capl-e2e
```

`make` creates the cluster and deletes it at the end.
Its files are in `work/e2e/<cluster>/`, and the checkout of Lodia is in `work/lodia`.

- A name has to begin with `capl-e2e`, and has at most 30 characters of `a-z`, `0-9` and `-`.
  It must not end in `-w`: the tenant of the run `x` is named `x-w`, and the run deletes every container of that name.
- The suite [refuses](../../docs/decisions/e2e-on-a-named-cluster.md) every other cluster.
- It also refuses to start with an environment variable that Helm or clusterctl would take instead of what it sets itself: `HELM_KUBE*`, `OVERRIDESFOLDER`, and all that the installed manifests name, such as `EXP_*`.

A run that you interrupt leaves its cluster behind.
Delete that one first, then its workers:

```sh
go tool kind delete cluster --name capl-e2e --kubeconfig work/e2e/capl-e2e/kubeconfig
docker rm --force --volumes $(docker ps --all --quiet --filter label=io.x-k8s.kind.cluster=capl-e2e-w)
```

## When one fails

CI uploads `<job>-artifacts`, and `gh run download <run id>` fetches them.
`make` leaves the same in `work/e2e/<cluster>/artifacts/`, until the next run.

| Path | Holds |
|---|---|
| `objects/<namespace>/` | the objects of the management cluster, events too, and of Secrets and ConfigMaps only the metadata |
| `logs/<namespace>/` | the log of each container, and `….previous.log` if it restarted |
| `tenant/objects/` | the Nodes, pods, workloads and events of the cluster that the run made |
| `worker/<container>/` | the journal of kubelet and containerd, and the list of the containers |

Where to look first:

1. The job's log, for the step that failed and what it saw last.
2. `objects/capi-join/LodiaControlPlane.yaml`, and `ControlPlane.yaml` beside it, for the first condition that is not true.
3. `objects/capi-join/DevMachine.yaml`, if a worker does not join: its condition `BootstrapCompleted` has the output of `kubeadm join`.
   CAPD does not try a failed join again.
4. `logs/cluster-api-provider-lodia-system/`.

**No artifacts at all:** only an install or a step that fails writes them.
So the job failed before that or in a unit test, ran out of its whole time, or was cancelled: its log says which.

## Change how long a step may wait

Each wait has a bound, in `bounds_test.go`, `upgrade_test.go`, `minor_test.go` or `rotation_test.go`.
The bounds of a job have to fit into three times, the next always larger, and **nothing checks this**:

1. the sum of the job's bounds, with the install and the dump;
2. `E2E_TIMEOUT` of the target in the `Makefile`, with 2 minutes more for the calls between the waits;
3. `timeout` of the job in `ci.yml` or `nightly-rotation.yml`, with 10 minutes more for what is not the test.

## Move a version

Versions, checksums and digests stand in [`install_test.go`](install_test.go), but for these:

| What | Where |
|---|---|
| Lodia | `go.lodia.io/lodia/api` in both `go.mod`, and its commit as `LODIA_COMMIT` in the `Makefile` |
| Cluster API | also in both `go.mod` |
| kind's node | [`testdata/kind.yaml`](testdata/kind.yaml) |
| the clusters' Kubernetes | [`testdata_test.go`](testdata_test.go) |
| agnhost, the workload | [`scale_test.go`](scale_test.go) |
| ko | the `Makefile` and [`tool_test.go`](tool_test.go) |
| kustomize | the `Makefile` |
| Helm | [`ci.yml`](../../.github/workflows/ci.yml) and [`nightly-rotation.yml`](../../.github/workflows/nightly-rotation.yml) |
| the release that `e2e-upgrade` starts from | [`test/pin`](../pin/previous-release.yaml), after [each release](../../RELEASE.md#after-the-tag) |

Renovate moves agnhost, ko, kustomize and Helm, and the others move by hand.
The digest of an image:

```sh
go run github.com/google/go-containerregistry/cmd/crane@v0.22.1 digest <image>
```

Cluster API has a checksum for `metadata.yaml`, too.
The two versions of Kubernetes in `e2e-minor` have to be neighbours that Lodia runs, with images that [CAPD knows](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/test/infrastructure/kind/mapper.go).

## Why it is done this way

The install:

- **The build under test is `v<major>.<minor>.99`**, so that clusterctl takes it for newer than every release.
- **cert-manager is marked as installed by somebody else**, or clusterctl would install its own.
- **The creates after it are tried for a minute:** a webhook can be `Available` before its certificate is there.
- **The management cluster runs `OwnerReferencesPermissionEnforcement`**, which refuses an owner reference if the writer may not set the owner's finalizers.
  Some platforms run it, and the provider's rights have to be enough there.
  It knows a new kind of owner only after up to 30 seconds, and the install waits for that.
- **The provider serves its metrics without TLS and authentication** (`CAPI_INSECURE_DIAGNOSTICS`).
  A request through the API server's proxy carries no token, and the suite reads `rest_client_requests_total` that way.
  From the creation of the `Cluster` until `ControlPlaneInitialized` the provider may send at most 60 GET and PATCH requests.
  The PUTs are the leader's Lease, and they are left out by their method, since the metric does not name the resource.

The cluster:

- **The `DevCluster` is annotated with `cluster.x-k8s.io/managed-by`, and the suite marks it as provisioned.**
  Otherwise CAPD would start a load balancer, and the `Cluster` would take that one's endpoint.
- **The `LodiaControlPlane` sets `conntrack.maxPerCore` to 0**, since kube-proxy cannot set the kernel's limit from a container.

In `e2e`:

- **The move ends when clusterctl logs what blocks it.**
  Left alone it would wait for six minutes.
- **Every unpause first waits until both controllers report the pause.**
  Otherwise the `Paused` of before would pass for the one of after.
- **The Deployment is made while there is one worker**, so that its pod is there without a `nodeSelector`, and can move when the worker is drained.
- **The commands of the hand-over come from the guide itself, and run in kind's node**, which has kubectl and a kubeconfig of this cluster alone.
  They are started over halfway, as a person may, and again after a second delete, as a GitOps tool may prune twice.
- **The policy's binding goes for each delete of the `LodiaControlPlane` alone, and comes back right after it**, so that the `Cluster` is deleted under the policy.
- **`deletion.order: Oldest`** picks the same `Machine` as the annotation does, which the MachineSet may not have read yet.
- **The check of the drain reads events.**
  If `externalManagedControlPlane` were wrong, the `Machine` would go all the same, without a drain and with its Node left behind.
- **The suite dials the endpoint, and not the Service that the kubeconfig names**, which only the pods of the management cluster reach.
  The same API server answers there.
- **`RemoteConnectionProbe` is read 90 seconds after the old token was refused.**
  It stays `True` for [50 seconds](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/core/main.go#L196-L198) after the last probe that succeeded, and Cluster API may take [30](https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0/controllers/clustercache/cluster_cache.go#L768) to connect again.
- **The suite opens the tenant anew from the Secret.**
  Cluster API keeps the connection that it has, so a broken kubeconfig would not show.
- **The step that takes owner references away leaves those of `ControlPlane`, `ComponentCredential`, `Etcd` and the copied Secrets**, because the provider does not adopt [what nobody controls](../../docs/decisions/objects-of-another-controller-are-left-alone.md).
- **What Lodia and etcd-druid write does not count as a change**, when the suite looks whether the objects stand still.
  etcd-druid writes its status every 15 seconds.

In `e2e-upgrade`:

- **It waits for the new pod to hold the Lease.**
  clusterctl is done earlier, and the old manager's Lease has to run out first, which takes a minute.
- **The cluster is made from the last release's own testdata**, at its tag, but for the `DatastoreClass`.
  That is an object of Lodia's, and the run installs the tree's Lodia from the start.
- **It compares the times at which `Available` last changed**, since a look every few seconds could miss a change.

In `e2e-minor`:

- **A second MachineDeployment waits, and the first is not scaled.**
  Cluster API would hold back a new worker of the old version during the step and after it, so that would prove nothing.
- **Each look reads the `Machine`s first, then the `LodiaControlPlane`, then the `ControlPlane`.**
  All three only move forward, so in this order a `Machine` that came too early cannot be excused by a version that came after it.
- **`RollingOut` of the `Cluster` is read after the step, and has to have turned false after the last look at which Lodia was at work.**
  A look during the step could come before it is true or after it.
- **The MachineSet has to say once that the control plane is upgrading.**
  That no `Machine` comes would also be true of a MachineSet that does nothing.
  The text is Cluster API's, and may change with its version.

In `e2e-rotation`:

- **The manifest and the commands come from the page itself, and run in kind's node**, as those of the hand-over do.
  The page's wait runs 20 seconds at a time, again and again, since a docker call of the suite ends after 30.
- **The hashes in the `KubeadmConfig` of the second worker show when it was made.**
  Before the rotation and after it there is only one.
- **It compares the times at which `Ready` of the Nodes and `RemoteConnectionProbe` last changed**, for the same reason as `e2e-upgrade`.

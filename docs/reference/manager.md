# The manager

One Deployment, `cluster-api-provider-lodia-controller-manager` in the namespace `cluster-api-provider-lodia-system`, does all the work.

## Flags

They have the names and the defaults of Cluster API's kubeadm control plane provider, but for the first one:

| Flag | Default | What it sets |
|---|---|---|
| `--lodiacontrolplane-concurrency` | `10` | how many `LodiaControlPlane`s are worked on at once |
| `--namespace` | all | the one namespace to work in |
| `--watch-filter` | all | [which clusters](#only-some-clusters) to work on |
| `--sync-period` | `10m` | how often everything is looked at again, without an event |
| `--v` | `2` | how much is logged |
| `--logging-format` | `text` | `json` is the other one |
| `--diagnostics-address` | `:8443` | [metrics and diagnostics](#metrics-and-diagnostics) |
| `--insecure-diagnostics` | `false` | serves the metrics over plain HTTP, for everyone |
| `--tls-min-version`, `--tls-cipher-suites`, `--tls-curve-preferences` | | the TLS of that address |
| `--health-addr` | `:9440` | the probes |
| `--profiler-address` | off | pprof on an address of its own |
| `--leader-elect` | `false`, and `true` in the manifest | one replica works, the others wait |
| `--leader-elect-lease-duration` | `1m` | how long the others wait for a leader that is gone |
| `--leader-elect-renew-deadline` | `40s` | how long a leader tries to keep its lease |
| `--leader-elect-retry-period` | `5s` | the time between two tries |

`--help` lists them all.

## Metrics and diagnostics

`https://<pod>:8443/metrics` takes a token whose owner may `get` the path `/metrics`.
[Cluster API's page](https://cluster-api.sigs.k8s.io/user/guide/providers/observability) shows how to scrape it, since every provider works the same way.

The same address serves `/debug/pprof/`, and `/debug/flags/v` changes the log level of a running manager.
With `--insecure-diagnostics` both are gone.

## Only some clusters

With `--watch-filter=blue` the manager works on the clusters that carry the label `cluster.x-k8s.io/watch-filter: blue`.
Put it on the `Cluster` and on its `LodiaControlPlane`, with the same value.
If only one of them has it, or their values differ, nothing is promised.

## Several instances

Several instances of the provider from the released YAML are not supported.
A second install takes the rights of the first one away, because both share their ClusterRoleBindings.
`--namespace` and `--watch-filter` are there because Cluster API's contracts ask for them.

## Under cluster-api-operator

The operator turns the fields of `spec.manager` into flags.
This is what they do with the operator's v0.30.0.

### Fields that work

- `controller.groupKindConcurrency`
  Only with the key `LodiaControlPlane`.
- `cacheNamespace`
- `metrics.diagnosticsAddress`
  The container's port `metrics` stays 8443, so keep that port if a Service uses it.
- `metrics.insecureDiagnostics`
- `profilerAddress`
- `leaderElection.leaderElect`
  The operator wants every field of `leaderElection` when you set one.
  Then leave `resourceName` or `resourceNamespace` empty, or the manager exits.
- `leaderElection.leaseDuration`
- `leaderElection.renewDeadline`
- `leaderElection.retryPeriod`
- `syncPeriod`
- `verbosity`
  `1` leaves the level at 2, since the operator takes it for the default.
  For 1, set `--v` in `additionalArgs`.
- `additionalArgs`
  The way to set `--watch-filter` and the `--tls-*` flags.

### A field that works only as `:9440`

- `health.healthProbeBindAddress`
  The probes ask port 9440 in any case, so with another port the pod restarts for ever.

### Fields that make the manager exit at start

The operator writes a flag that the manager does not know.

- `controller.groupKindConcurrency`
  With any other key, also with `LodiaControlPlane.controlplane.lodia.io`, the form that the field's own description asks for.
- `maxConcurrentReconciles`
- `metrics.bindAddress`
- `leaderElection.resourceName`
  Together with `leaderElection.resourceNamespace` and `leaderElect: true`.
- `webhook.host`
- `webhook.port`
- `webhook.certDir`
  The provider has no webhooks.
- `featureGates`
  It has no feature gates either.

### Fields that break the probes

The operator moves the probes to a path that the manager does not serve.

- `health.livenessEndpointName`
- `health.readinessEndpointName`

### Fields the operator ignores

- `gracefulShutDown`
- `controller.cacheSyncTimeout`
- `controller.recoverPanic`
- `leaderElection.resourceLock`
- `leaderElection.resourceNamespace`
  While `leaderElection.resourceName` is empty.

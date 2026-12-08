# The provider runs no admission webhooks: every rule is CEL in the CRD schema, and the rules of Lodia's spec are repeated there

Decided 2026-10-26.

## Decision

- The contract asks for no webhook, and every rule of the provider's CRDs is CEL in the schema, as in Lodia ([CLAUDE.md][lo-claude], [Lodia's decision](https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/docs/decisions/no-admission-webhooks.md)).
- The pass-through fields reuse the nested types of `go.lodia.io/lodia/api`, so their CEL comes along, and with it the flags `extraArgs` refuses by kind, the names `featureGates` takes and pod validation's rules on `placement` and `resources` ([field reference][lo-ref-fields]).
  The rules that Lodia puts on `ControlPlaneSpec` and its fields (required, immutable, an `apiServer.certSANs` that cannot change ([rule][lo-certsans-immutable]), set at creation only, set only where `apiserver-proxy` runs, a konnectivity host that is the advertise address ([rule][lo-konnectivity-advertise]), the replicas of `highAvailability`, a JWT issuer that kube-apiserver refuses, an encryption provider that cannot change, a controller manager gate that kube-apiserver does not set to the same value, and `CoordinatedLeaderElection` on the scheduler without it on kube-apiserver, or on kube-apiserver without `coordination.k8s.io/v1beta1` in `runtime-config`) are repeated in the provider's CRD, and `api/v1alpha1/crd_test.go` fails when the two schemas drift, as Lodia's own [`etcddruid_test.go`][lo-etcddruid-test] does for etcd-druid's.
- Rules that name `spec.networking` stay Lodia's, since the network comes from the `Cluster`: `networking` itself, which never changes ([rule][lo-network-immutable]), the family and ranges of an IP host, konnectivity host or advertise address, the advertise address that an IPv6 first service range needs where `apiserver-proxy` runs, the node mask sizes beside the pod ranges ([addresses][lo-network-addresses], [node masks][lo-ref-masks]), and a JWT issuer equal to the default ServiceAccount issuer, `https://kubernetes.default.svc.<networking.clusterDomain>`, which signs while `serviceAccount` sets neither `issuer` nor `discovery` ([rule][lo-jwt-default]); Lodia's API server refuses the `ControlPlane`, and the provider reports `Refused`.

## Why

- What a webhook costs, and what CEL in the schema replaces, is Lodia's reasoning, which this decision shares ([Lodia's decision](https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/docs/decisions/no-admission-webhooks.md)).
- A rule that names `spec.networking` could not be repeated in the provider's CRD, which has no `networking`: the `Cluster` supplies it.
- The rules that keep `endpoint.loadBalancer.host`, `endpoint.loadBalancer.konnectivity.host` and `apiServer.advertiseAddress` stay repeated though they keep a value Lodia refuses (decided 2026-11-23): Lodia keeps `networking`, so such a value is refused at the first apply, before any tenant exists, and creating the `LodiaControlPlane` again loses nothing.
  Holding them only once Lodia's `ControlPlane` exists would rest on a fact the CRD's CEL cannot see, and `api/v1alpha1/crd_test.go` would allow it as an exception, so the provider would accept a change Lodia does not keep.

## Consequences

- A network or a name that Lodia refuses, a CIDR with bits set beyond its prefix ([rule][lo-cidr]), which Cluster API admits ([validation][wh-cidr]), an IP `endpoint.loadBalancer.host`, `endpoint.loadBalancer.konnectivity.host` or advertise address that does not fit the network, an IPv6 first service range without an advertise address where `apiserver-proxy` runs, a node mask size that does not fit the pod ranges, or a JWT issuer that is the default ServiceAccount issuer, is accepted by the `LodiaControlPlane` and refused when the provider applies the `ControlPlane`; the condition `Refused` carries the server's message.
  Every other rule of Lodia's spec refuses the `LodiaControlPlane`'s own apply, with Lodia's message.
  The provider's CRD repeats Lodia's rules that keep `endpoint.loadBalancer.host`, `endpoint.loadBalancer.konnectivity.host` and `apiServer.advertiseAddress` as they were created, set or not ([`host` and `konnectivity.host`][lo-host-immutable], [`advertiseAddress`][lo-advertise-immutable]), so none can be corrected in place: the `LodiaControlPlane`, or its `Cluster`, is deleted and created again with the corrected value.
- A move of the pin of `go.lodia.io/lodia/api` that changes Lodia's spec changes the provider's CRDs: `make generate` writes them, and `make verify` fails until the result is committed.

## Code

- `api/v1alpha1/lodiacontrolplane_types.go` and `lodiacontrolplanetemplate_types.go` — the markers that make the CRDs; `api/crds` is generated from them ([where the CRDs come from](../README.md#the-api-module)).
- `api/v1alpha1/crd_test.go` — `TestTheSpecPassesLodiasSchemaThrough` compares the two schemas but for `networking`, `paused` and the rules that name `self.networking`; `TestTheTemplateIsTheSpecWithoutWhatTheClusterSets`.
- `internal/controller/report_test.go` — `TestANameLodiaRefusesIsReportedAndNothingIsCreated`; `internal/controller/template_test.go` — `TestATemplateWithHighAvailabilityAndOneAPIServerIsRefused`.

<!-- Cluster API v1.15.0-beta.0 -->
[wh-cidr]: https://github.com/kubernetes-sigs/cluster-api/blob/v1.15.0-beta.0/core/webhooks/admission/cluster.go#L794-L806

<!-- Lodia at f91168b -->
[lo-etcddruid-test]: https://github.com/lodia-io/lodia/blob/f91168b1248dc18151a0c2d442fe2050593a0866/test/api/etcddruid_test.go

<!-- Lodia at acd22a7, v0.1.0-alpha.3 -->
[lo-cidr]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/common_types.go#L11-L15
[lo-ref-fields]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L37-L54
[lo-ref-masks]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/docs/api/controlplane.md?plain=1#L46
[lo-network-addresses]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L51-L59
[lo-certsans-immutable]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L55
[lo-jwt-default]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L70
[lo-network-immutable]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L103
[lo-host-immutable]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L171
[lo-advertise-immutable]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L54
[lo-konnectivity-advertise]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/api/v1alpha1/controlplane_types.go#L60
[lo-claude]: https://github.com/lodia-io/lodia/blob/acd22a74f49f3c0a898deee8d1a960ca78ccc746/CLAUDE.md?plain=1#L36

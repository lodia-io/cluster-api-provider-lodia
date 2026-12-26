# The provider has no admission webhooks, and its CRD repeats Lodia's rules

Decided 2026-10-26, and the rule on the minor version on 2026-12-26.

## Decision

- Every rule is CEL in the CRD's schema, as [in Lodia](https://github.com/lodia-io/lodia/blob/dc00762473881949bd1bb069b969a663c706b6ab/docs/decisions/no-admission-webhooks.md).
- The fields that go to Lodia have the types of `go.lodia.io/lodia/api`, so the rules on those types come along.
- The rules that Lodia puts on its `spec` as a whole are repeated in the provider's CRD.
  A test fails when the two schemas differ.
- **The rules that name `spec.networking` stay Lodia's alone.**
  So does the one that keeps a minor version from going back, since it reads the `status` of the `ControlPlane`.
  Lodia's API server refuses the `ControlPlane`, and the provider reports [`Refused`](../reference/conditions.md#ready).
- What no schema can see is a delete.
  Admission policies refuse that of [the CRD](the-crd-is-deleted-only-once-confirmed.md), and that of [a `LodiaControlPlane` while its `Cluster` lives](a-lodiacontrolplane-is-deleted-only-with-its-cluster.md).
  They are no webhooks: the API server evaluates them by itself.

## Why

- A webhook that is down blocks the objects that it checks.
  Cluster API's contract asks for none.
- The network comes from the `Cluster`, so a `LodiaControlPlane` has no field that such a rule could read.

## Rejected

- **Letting `endpoint.loadBalancer.host`, its `konnectivity.host` and `apiServer.advertiseAddress` change until a `ControlPlane` exists.**
  Lodia may refuse a value that fits the rules but not the network, and it cannot be mended in place then.
  But nothing runs yet, so to delete the `Cluster` and create both again loses only what the infrastructure provider has made.
  The CRD's rules cannot see whether a `ControlPlane` exists, and the provider would take a change that Lodia refuses.

## Consequences

- A mistake that the schema can see is refused at once, with Lodia's message.
  The rest is accepted at first and reported later: what [does not fit the network](../reference/fields.md#the-network), and a name or a version that Lodia does not take.
- A new version of Lodia's API changes the provider's CRDs, too: `make generate` writes them.

## Code

- The markers in `api/v1alpha1`, from which `api/crds` is generated.
- `api/v1alpha1/crd_test.go` — `TestTheSpecPassesLodiasSchemaThrough` compares the schemas.

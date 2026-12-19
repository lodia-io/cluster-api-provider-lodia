# Verify a release

Every release but `v0.1.0-alpha.1` is signed, and carries an attestation of how it was built.
You can check the image and both files before you install them.

You need [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) v3 or later.
You also need the [GitHub CLI](https://cli.github.com) v2.102.0 or later: an older one [accepts too much](https://github.com/cli/cli/releases/tag/v2.102.0).

Download the files and their signatures, and read the image's digest:

```sh
TAG=v0.1.0-alpha.9
REPO=lodia-io/cluster-api-provider-lodia
gh release download "$TAG" -R "$REPO"
IMAGE=ghcr.io/$REPO@$(grep -o 'sha256:[0-9a-f]\{64\}' control-plane-components.yaml)
```

## The signatures

```sh
SIGNER=https://github.com/$REPO/.github/workflows/release.yml@refs/tags/$TAG
ISSUER=https://token.actions.githubusercontent.com

cosign verify "$IMAGE" \
  --certificate-identity "$SIGNER" --certificate-oidc-issuer "$ISSUER"
for file in control-plane-components.yaml metadata.yaml; do
  cosign verify-blob "$file" --bundle "$file.sigstore.json" \
    --certificate-identity "$SIGNER" --certificate-oidc-issuer "$ISSUER"
done
```

The image of each platform is signed as well, so its own digest passes, too.

## The attestations

```sh
for subject in "oci://$IMAGE" control-plane-components.yaml metadata.yaml; do
  gh attestation verify "$subject" -R "$REPO" \
    --signer-workflow "$REPO/.github/workflows/release.yml" --source-ref "refs/tags/$TAG"
done
```

Do not leave `--source-ref` out.
Without it the command accepts a run of that workflow on any branch.
It also accepts the `metadata.yaml` of an older release, which often is the same file.

## Accept every release

An admission policy has to accept releases that do not exist yet.
For those, cosign takes a pattern in place of `--certificate-identity`:

```sh
--certificate-identity-regexp '^https://github\.com/lodia-io/cluster-api-provider-lodia/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
```

## A build of `main`

[These builds](install.md#a-build-of-main) are signed as well, by another workflow, and have no attestation.
The branch `builds` holds the bundle beside the file:

```sh
REPO=lodia-io/cluster-api-provider-lodia
FILE=control-plane-components.yaml
curl -fsSLO "https://raw.githubusercontent.com/$REPO/builds/$FILE" \
  -fsSLO "https://raw.githubusercontent.com/$REPO/builds/$FILE.sigstore.json"
cosign verify-blob "$FILE" --bundle "$FILE.sigstore.json" \
  --certificate-identity "https://github.com/$REPO/.github/workflows/ci.yml@refs/heads/main" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The file names its image by digest, and `cosign verify` takes the same identity for that.

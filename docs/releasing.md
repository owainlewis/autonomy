# Release candidates and installation

The public download pipeline is not yet active. The manual **Release candidate** workflow builds unsigned, checksummed archives for Linux and macOS, each on amd64 and arm64, from an exact reviewed main commit with successful CI. Cross-build checks are not native install tests. It never creates tags, releases or deployments.

## Build and verify

Run the workflow on main, providing an unused version and the full reviewed main SHA. It checks the matching successful push CI run, rejects existing release versions, builds each target twice, and verifies the complete four-archive set against its checksums, manifest, archive file modes and reviewed source files. Re-running an unpublished candidate is allowed; overwriting a released version or moving its tag is not.

The optional **attest** input creates public keyless [GitHub/Sigstore build provenance](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations) for the verified archives. It is off by default. These attestations prove the workflow and source of the archive bytes, not OS code signing, notarization, code safety, or release approval. No personal signing keys are needed or stored. Candidates without provenance cannot be promoted under the proposed release policy.

For a local unsigned candidate from a clean checkout:

```sh
python3 scripts/package_release.py --version v0.1.0-rc.1 --target linux-amd64
```

For a complete downloaded matrix use the verification gate (replace the revision with the full source SHA):

```sh
python3 scripts/verify_candidate.py --version v0.1.0-rc.1 --revision REVIEWED_COMMIT_SHA --directory candidate
```

For an attested archive, verify its provenance with the GitHub CLI, the expected repository, workflow and source commit:

```sh
gh attestation verify autonomy-v0.1.0-rc.1-linux-amd64.zip \
  --repo owainlewis/autonomy \
  --signer-workflow owainlewis/autonomy/.github/workflows/release-dry-run.yml \
  --source-digest REVIEWED_COMMIT_SHA --deny-self-hosted-runners
```

Verify the archive against its accompanying SHA-256 file (on macOS use `shasum -a 256 -c` instead):

```sh
sha256sum -c autonomy-v0.1.0-rc.1-linux-amd64.zip.sha256
unzip autonomy-v0.1.0-rc.1-linux-amd64.zip -d autonomy
cd autonomy
./autonomy -config config.example.json
```

Open `http://127.0.0.1:8796`. No Go installation is needed to run an approved archive. Do not bypass operating-system security warnings for unsigned builds. Checksums establish integrity against a trusted checksum, not publisher identity. Platform code signing/notarization, a verified installer and upgrades are separate release gates.

## Promotion policy (not enabled)

The owner must approve the exact candidate run, revision, version and SHA-256 digests after review of successful CI, target-native clean install and upgrade evidence, dependency/license inventory, signed provenance, and supported-platform signing requirements. Configure a protected publishing environment or equivalent separately reviewed owner gate before adding any write-enabled promotion workflow. A candidate build is not that approval.

The promotion step must recheck the full candidate matrix and verify provenance for all archives. Immediately before creating a release, re-read all existing tags and releases and reject reuse of any version or tag, even if the existing SHA matches. Never force-update a tag or overwrite assets. Create a draft for the reviewed commit, attach the exact verified bytes, verify again, then publish only with explicit owner approval. If an attempt is interrupted after tag or draft creation, report and investigate; do not automatically retry or delete the existing tag/release. Roll back by directing users to a known-good immutable release, not changing a published version.

No publishing workflow, signing credentials, public installer, tag, release or deployment is configured by this change. The first release requires evidence and explicit owner approval. Do not publish signed/notarized claims until the corresponding platform process has been verified.

The package includes an executable, documentation, examples and dependency notices, never local databases, credentials or logs. See the [operating guide](operating.md) before configuring agent credentials or exposing the service beyond loopback.

# Release candidates and installation

The public download pipeline is not yet active. A manual release dry-run builds unsigned, checksummed archives for Linux and macOS, each on amd64 and arm64. It does not tag, publish or deploy. A release requires a reviewed exact source revision, dependency inventory review, successful target-native smoke tests, provenance and an owner-approved publishing/signing step; these are tracked roadmap work.

Build a candidate from a clean checkout:

```sh
python3 scripts/package_release.py --version v0.1.0-rc.1 --target linux-amd64
```

Verify the archive against its accompanying SHA-256 file (on macOS use `shasum -a 256 -c` instead):

```sh
sha256sum -c autonomy-v0.1.0-rc.1-linux-amd64.zip.sha256
unzip autonomy-v0.1.0-rc.1-linux-amd64.zip -d autonomy
cd autonomy
./autonomy -config config.example.json
```

Open `http://127.0.0.1:8796`. No Go installation is needed to run an approved archive. Do not bypass operating-system security warnings for unsigned builds. Checksums establish integrity against a trusted checksum, not publisher identity. A verified installer, upgrade path, artifact signing and provenance remain separate release gates. No signing keys belong in source control.

The package includes an executable, documentation, examples and dependency notices, never local databases, credentials or logs. See the [operating guide](operating.md) before configuring agent credentials or exposing the service beyond loopback.

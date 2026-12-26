set positional-arguments

# List the developer operations.
default:
    @just --list

# Format Go source.
fmt:
    gofmt -w *.go

# Fail if Go formatting would change.
fmt-check:
    test -z "$(gofmt -l *.go)"

# Validate shell, embedded JS and Go.
lint:
    for file in scripts/codex-ping.sh examples/synthetic/*.sh; do sh -n "$file"; done
    python3 scripts/check_ui.py
    go vet ./...

# Run the Python and Go test suites.
test:
    python3 -m unittest discover -s scripts -p "test_*.py"
    go test ./...

# Run tests with the Go race detector.
race:
    python3 -m unittest discover -s scripts -p "test_*.py"
    go test -race ./...

# Standard local pre-PR checks.
check: fmt-check lint test

# The same checks in CI, including race detection and a binary build.
ci: fmt-check lint race build

# Build one native executable in the checkout.
build:
    CGO_ENABLED=0 go build -trimpath -o autonomy .

# Run from source with an explicit local configuration and state path.
run config="config.example.json" db="autonomy-go.sqlite3" listen="127.0.0.1:8796":
    go run . -config "$1" -db "$2" -listen "$3"

# Remove only the generated executable; leave databases, configs and packages intact.
clean:
    rm -f -- autonomy

# Build an unsigned archive from a clean checkout; defaults to the host target.
package version target="host":
    target="$2"; if [ "$target" = host ]; then target="$(go env GOHOSTOS GOHOSTARCH | paste -sd- -)"; fi; python3 scripts/package_release.py --version "$1" --target "$target"

# Build twice in a disposable directory; verify archive/checksum reproducibility.
package-check version target="host":
    #!/bin/sh
    set -eu
    target="$2"
    if [ "$target" = host ]; then target="$(go env GOHOSTOS GOHOSTARCH | paste -sd- -)"; fi
    tmp="$(mktemp -d)"
    trap 'rm -rf -- "$tmp"' EXIT
    python3 scripts/package_release.py --version "$1" --target "$target" --output "$tmp/one"
    python3 scripts/package_release.py --version "$1" --target "$target" --output "$tmp/two"
    cmp "$tmp/one/"*.zip "$tmp/two/"*.zip
    cmp "$tmp/one/"*.sha256 "$tmp/two/"*.sha256
    python3 -c 'import hashlib,pathlib,sys; p=next(pathlib.Path(sys.argv[1]).glob("*.zip")); expected=f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n"; assert p.with_suffix(".zip.sha256").read_text()==expected; print("Archive and SHA-256 reproducibility verified")' "$tmp/one"

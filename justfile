check:
    test -z "$(gofmt -l *.go)"
    for file in scripts/codex-ping.sh examples/synthetic/*.sh; do sh -n "$file"; done
    python3 -m unittest discover -s scripts -p "test_*.py"
    python3 scripts/check_ui.py
    go vet ./...
    go test ./...

run:
    go run . -config config.example.json

build:
    CGO_ENABLED=0 go build -trimpath -o autonomy .

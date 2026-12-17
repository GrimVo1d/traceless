#!/bin/sh
# Run from the repository root. Only tool definitions enter the build
# context. The offline lint container sees the Go packages and dependencies.
set -eu
go vet ./...
go test -race -count=1 ./...
go test ./internal/core -run '^$' -bench BenchmarkCleanup -benchmem -benchtime=200ms

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go mod vendor -o "$work/vendor"
docker build -q -t traceless-quality tools/quality
docker run --rm --network none \
    -v "$PWD/go.mod:/src/go.mod:ro" -v "$PWD/go.sum:/src/go.sum:ro" \
    -v "$PWD/cmd:/src/cmd:ro" -v "$PWD/internal:/src/internal:ro" \
    -v "$work/vendor:/src/vendor:ro" traceless-quality
sh tools/docxcheck/test.sh

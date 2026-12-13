#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

echo "==> Checking gofmt"
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
  printf 'Unformatted Go files:\n%s\n' "$unformatted" >&2
  exit 1
fi

echo "==> Running go vet"
go vet ./...

echo "==> Running go test -race"
go test -race -count=1 ./...

echo "==> Running ShellCheck"
shellcheck -s bash bootstrap.sh aliases/bash.sh scripts/check-repo.sh

echo "==> Verifying cross-OS builds"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os="${target%/*}"
  arch="${target#*/}"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -o /dev/null ./cmd/labrig
done

echo "==> All checks passed."

#!/bin/sh
# Build the dashboard, four platform binaries and the release packages:
# one client package per platform and one server package per Linux
# architecture, listed with their hashes in dist/release/manifest.json.
set -eu
cd "$(dirname "$0")/.."
(cd web && npm ci --ignore-scripts && npm run build)
version=$(sed -n 's/^var Version = "\(.*\)"/\1/p' internal/cli/cli.go)
[ -n "$version" ] || { echo 'version not found in internal/cli/cli.go' >&2; exit 1; }
build=$(git rev-parse --short=12 HEAD)
[ -z "$(git status --porcelain)" ] || build="$build-dirty"
rm -rf dist/bin dist/release
mkdir -p dist/bin
for target in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do
  CGO_ENABLED=0 GOOS="${target%-*}" GOARCH="${target#*-}" \
    go build -trimpath -ldflags "-s -w -X ael/internal/cli.Build=$build" -o "dist/bin/ael-$target" ./cmd/ael
done
native="$(go env GOOS)-$(go env GOARCH)"
reported=$("dist/bin/ael-$native" version --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])')
[ "$reported" = "$version" ] || { echo "binary reports $reported, source says $version" >&2; exit 1; }
python3 scripts/release_package.py --binaries dist/bin --out dist/release --publication "${RELEASE_PUBLICATION:-local_unpublished}"

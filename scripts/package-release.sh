#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 2 || ! $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "Usage: $0 vMAJOR.MINOR.PATCH output-directory" >&2
  exit 2
fi
version=${1#v}
out=$2
mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

archives=()
for os in linux darwin; do
  for arch in amd64 arm64; do
    archive="np_${version}_${os}_${arch}.tar.gz"
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X main.version=$version" -o "$work/np" ./cmd/np
    COPYFILE_DISABLE=1 tar -czf "$out/$archive" -C "$work" np
    archives+=("$archive")
  done
done
(
  cd "$out"
  if command -v sha256sum >/dev/null; then
    sha256sum "${archives[@]}"
  else
    shasum -a 256 "${archives[@]}"
  fi > SHA256SUMS
)

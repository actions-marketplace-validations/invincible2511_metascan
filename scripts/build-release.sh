#!/usr/bin/env bash
# Builds release archives and checksums into dist/.
# Usage: scripts/build-release.sh v1.2.3 [os/arch ...]
set -euo pipefail
cd "$(dirname "$0")/.."

version=${1:?version is required, for example v1.2.3}
shift
targets=("$@")
if [ ${#targets[@]} -eq 0 ]; then
  targets=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)
fi

rm -rf dist
mkdir dist
for target in "${targets[@]}"; do
  os=${target%/*} arch=${target#*/}
  bin=metascan
  [ "$os" = windows ] && bin=metascan.exe
  dir=dist/${os}_${arch}
  mkdir "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/$bin" ./cmd/metascan
  cp LICENSE README.md "$dir"
  # No version in the name, so releases/latest/download/ links stay valid.
  tar -czf "dist/metascan_${os}_${arch}.tar.gz" -C "$dir" "$bin" LICENSE README.md
  rm -r "$dir"
done
cd dist
sha256sum -- *.tar.gz > checksums.txt

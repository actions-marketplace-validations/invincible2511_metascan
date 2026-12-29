#!/usr/bin/env bash
# Runs the GitHub Action: get metascan, write the job summary, set the exit code.
set -euo pipefail

bin=${INPUT_METASCAN:-}
if [ -z "$bin" ]; then
  case "$RUNNER_OS" in
    Linux) os=linux ;; macOS) os=darwin ;; Windows) os=windows ;;
    *) echo "::error::metascan has no build for $RUNNER_OS"; exit 2 ;;
  esac
  case "$RUNNER_ARCH" in
    X64) arch=amd64 ;; ARM64) arch=arm64 ;;
    *) echo "::error::metascan has no build for $RUNNER_ARCH"; exit 2 ;;
  esac
  archive=metascan_${os}_${arch}.tar.gz
  url=${METASCAN_DOWNLOAD_URL:-https://github.com/invincible2511/metascan/releases/download/$INPUT_VERSION}
  dir=$(mktemp -d)
  curl -fsSL --retry 3 -o "$dir/$archive" "$url/$archive"
  curl -fsSL --retry 3 -o "$dir/checksums.txt" "$url/checksums.txt"
  sha256=sha256sum
  command -v sha256sum > /dev/null || sha256="shasum -a 256"
  want=$(awk -v f="$archive" '{ sub(/^\*/, "", $2) } $2 == f { print $1 }' "$dir/checksums.txt")
  got=$($sha256 < "$dir/$archive" | cut -d' ' -f1)
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "::error::checksum of $archive does not match checksums.txt"
    exit 2
  fi
  tar -xzf "$dir/$archive" -C "$dir"
  bin=$dir/metascan
fi

args=(diff)
[ -n "${INPUT_ALLOW:-}" ] && args+=(--allow "$INPUT_ALLOW")

code=0
"$bin" "${args[@]}" --fail-on "$INPUT_FAIL_ON" -- "$INPUT_OLD" "$INPUT_NEW" || code=$?
if [ "$code" -le 1 ]; then
  "$bin" "${args[@]}" --fail-on none --format markdown -- "$INPUT_OLD" "$INPUT_NEW" 2> /dev/null >> "$GITHUB_STEP_SUMMARY"
fi
exit "$code"

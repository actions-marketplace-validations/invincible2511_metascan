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

if [ -z "${INPUT_OLD:-}${INPUT_NEW:-}" ]; then
  config=${INPUT_CONFIG:-metascan.json}
  if [ -n "${INPUT_ALLOW:-}" ]; then
    echo "::error::set allow in $config instead; the allow input is for old and new"
    exit 2
  fi
  args=(check --config "$config" --summary-file "$GITHUB_STEP_SUMMARY")
  [ -n "${INPUT_FAIL_ON:-}" ] && args+=(--fail-on "$INPUT_FAIL_ON")
  base=${INPUT_BASE:-}
  if [ -z "$base" ] && [ -n "${GITHUB_BASE_REF:-}${INPUT_MERGE_GROUP_BASE:-}" ]; then
    in_repo() { git -C "$(dirname "$config")" "$@"; }
    # If the workflow checked out a fork, origin belongs to the contributor.
    remote=origin
    url=$(in_repo remote get-url origin | tr '[:upper:]' '[:lower:]')
    repository=$(tr '[:upper:]' '[:lower:]' <<< "$GITHUB_REPOSITORY")
    case ${url%.git} in
      */"$repository" | *:"$repository") from=origin ;;
      *) remote=upstream from=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY ;;
    esac
    # actions/checkout fetches one commit only, unless told otherwise. A fetch
    # with --depth would cut the history of a deeper clone.
    depth=
    [ "$(in_repo rev-parse --is-shallow-repository)" = true ] && depth=--depth=1

    if [ -n "${INPUT_MERGE_GROUP_BASE:-}" ]; then
      base=$INPUT_MERGE_GROUP_BASE
    elif [ "${GITHUB_EVENT_NAME:-}" = pull_request ] && [ "$(in_repo rev-parse HEAD)" = "${GITHUB_SHA:-}" ]; then
      # GitHub tests a merge commit whose first parent is the target branch as
      # it was then. The branch itself may have moved on.
      parents=$(in_repo cat-file commit HEAD | awk '/^$/ { exit } $1 == "parent" { print $2 }')
      [ "$(wc -w <<< "$parents")" -eq 2 ] && base=${parents%%$'\n'*}
    fi
    if [ -n "$base" ]; then
      in_repo cat-file -e "$base^{commit}" 2> /dev/null || in_repo fetch --quiet --no-tags $depth "$from" "$base" || exit 2
    else
      # Always fetch: a reused checkout can hold an old copy of the branch.
      base=$remote/$GITHUB_BASE_REF
      in_repo rev-parse --verify --quiet "refs/remotes/$base" > /dev/null && depth=
      in_repo fetch --quiet --no-tags $depth "$from" "+refs/heads/$GITHUB_BASE_REF:refs/remotes/$base" || exit 2
    fi
  fi
  [ -n "$base" ] && [ "$base" != none ] && args+=(--base "$base")
  exec "$bin" "${args[@]}"
fi
if [ -z "${INPUT_OLD:-}" ] || [ -z "${INPUT_NEW:-}" ]; then
  echo "::error::set both old and new, or neither to check the live sources in metascan.json"
  exit 2
fi
if [ -n "${INPUT_BASE:-}${INPUT_CONFIG:-}" ]; then
  echo "::error::config and base cannot be used with old and new"
  exit 2
fi

args=(diff)
[ -n "${INPUT_ALLOW:-}" ] && args+=(--allow "$INPUT_ALLOW")

code=0
"$bin" "${args[@]}" --fail-on "${INPUT_FAIL_ON:-breaking}" -- "$INPUT_OLD" "$INPUT_NEW" || code=$?
if [ "$code" -le 1 ]; then
  "$bin" "${args[@]}" --fail-on none --format markdown -- "$INPUT_OLD" "$INPUT_NEW" 2> /dev/null >> "$GITHUB_STEP_SUMMARY"
fi
exit "$code"

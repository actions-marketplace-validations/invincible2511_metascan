#!/usr/bin/env bash
# Tests scripts/action.sh with a pull request that drops a column and
# regenerates its own snapshot. Needs an empty PostgreSQL database.
# Usage: DATABASE_URL=postgres://... scripts/test-action.sh METASCAN_BINARY NEW_DIRECTORY
# PSQL can replace the default command that runs SQL from standard input.
set -euo pipefail
bin=$1
work=$2
action=$(cd "$(dirname "$0")" && pwd)/action.sh
mkdir "$work"
work=$(cd "$work" && pwd)

sql() { ${PSQL:-psql -q -v ON_ERROR_STOP=1 -d "$DATABASE_URL"} <<< "$1"; }
git() { command git -c user.name=test -c user.email=test@example.com -c commit.gpgsign=false -c core.autocrlf=false "$@"; }

origin=$work/origin
git init -q -b main "$origin"
cat > "$origin/metascan.json" <<'JSON'
{"version": "1", "sources": [{"type": "postgres", "dsn_env": "DATABASE_URL", "schemas": ["public"], "snapshot": "schema/snapshot.json"}]}
JSON
sql "CREATE TABLE action_test (id bigint PRIMARY KEY, note text);"
trap 'sql "DROP TABLE IF EXISTS action_test;"' EXIT
"$bin" check --config "$origin/metascan.json" --update
git -C "$origin" add -A
git -C "$origin" commit -q -m "Add table"
git -C "$origin" switch -q -c feature
sql "ALTER TABLE action_test DROP COLUMN note;"
"$bin" check --config "$origin/metascan.json" --update
git -C "$origin" commit -q -a -m "Drop column"
# GitHub tests a merge commit of the target branch and the pull request.
git -C "$origin" switch -q -c pull main
git -C "$origin" merge -q --no-ff -m "Merge" feature
merge=$(git -C "$origin" rev-parse HEAD)
before_merge=$(git -C "$origin" rev-parse main)
# file:// because git ignores --depth for a plain path.
url=file://$origin
[[ "$origin" == /[a-z]/* ]] && url=file://$(cygpath -m "$origin" | sed 's|^|/|')
git clone -q "$url" "$work/stale" # its origin/main does not follow what comes next
git -C "$work/stale" switch -q feature
# Main moves on: a colleague adds a column that this pull request lacks.
git -C "$origin" switch -q main
sed -i 's/"position": 2/"position": 3/; s/"name": "note"/"name": "later"/' "$origin/schema/snapshot.json"
git -C "$origin" commit -q -a -m "Later work"
git clone -q --depth 1 --branch pull "$url" "$work/shallow"
git clone -q --branch pull "$url" "$work/full"
git clone -q --depth 1 --branch feature "$url" "$work/head"
git -C "$origin" config uploadpack.allowReachableSHA1InWant true
# A contributor whose own main already has the change and its snapshot.
git clone -q --bare "$url" "$work/theirs"
git -C "$work/theirs" update-ref refs/heads/main refs/heads/feature
git clone -q --branch feature "${url%/origin}/theirs" "$work/fork"
# Main after the pull request was merged: HEAD is an old merge commit.
git clone -q --bare "$url" "$work/merged/origin"
git -C "$work/merged/origin" update-ref refs/heads/main "$merge"
git clone -q --branch main "${url%/origin}/merged/origin" "$work/target"

failed=0
# expect NAME WANT_EXIT_CODE WANT_IN_SUMMARY DIRECTORY VARIABLE=VALUE...
expect() {
  local name=$1 want=$2 text=$3 dir=$4 code=0
  shift 4
  : > "$work/summary.md"
  (cd "$work/$dir" && env GITHUB_EVENT_NAME=push GITHUB_BASE_REF= GITHUB_SHA= INPUT_MERGE_GROUP_BASE= GITHUB_SERVER_URL="${url%/origin}" GITHUB_REPOSITORY=origin GITHUB_STEP_SUMMARY="$work/summary.md" INPUT_METASCAN="$bin" "$@" "$action") > "$work/log.txt" 2>&1 || code=$?
  if [ "$code" = "$want" ] && grep -qF -- "$text" "$work/summary.md" "$work/log.txt"; then
    echo "ok: $name"
  else
    echo "FAILED: $name: exit $code, want $want with \"$text\""
    cat "$work/log.txt"
    failed=1
  fi
}

pr=(GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=main GITHUB_SHA="$merge")
expect "pull request, one commit fetched" 1 "field note" shallow "${pr[@]}"
if grep -q "field later" "$work/summary.md"; then echo "FAILED: compared with work that landed later"; failed=1; fi
expect "pull request, full history" 1 "field note" full "${pr[@]}"
if grep -q "field later" "$work/summary.md"; then echo "FAILED: compared with work that landed later"; failed=1; fi
expect "checkout of the branch, not the merge" 1 "git does not know where this branch left origin/main" head "${pr[@]}"
expect "reused checkout with an old origin/main" 1 "field note" stale "${pr[@]}"
if [ "$(git -C "$work/stale" rev-parse origin/main)" != "$(git -C "$origin" rev-parse main)" ]; then echo "FAILED: origin/main was not fetched"; failed=1; fi
if [ "$(git -C "$work/stale" rev-parse --is-shallow-repository)" != false ]; then echo "FAILED: a full clone became shallow"; failed=1; fi
expect "checkout of a fork" 1 "field note" fork "${pr[@]}" GITHUB_EVENT_NAME=pull_request_target
expect "pull_request_target without the pull request" 0 "no schema changes" target "${pr[@]}" GITHUB_EVENT_NAME=pull_request_target GITHUB_SHA="$merge"
expect "merge queue" 1 "field note" full GITHUB_EVENT_NAME=merge_group INPUT_MERGE_GROUP_BASE="$before_merge"
expect "fail-on none still reports" 0 "field note" full "${pr[@]}" INPUT_FAIL_ON=none
expect "base none uses this checkout" 0 "no schema changes" shallow "${pr[@]}" INPUT_BASE=none
expect "push uses this checkout" 0 "no schema changes" shallow
expect "explicit base" 1 "field note" full INPUT_BASE="$before_merge"
expect "missing target branch" 2 "refs/heads/gone" head GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=gone GITHUB_SHA="$merge"
expect "missing configuration" 2 "nope.json" shallow INPUT_CONFIG=nope.json
expect "old without new" 2 "set both old and new" shallow INPUT_OLD=schema/snapshot.json
expect "allow without old and new" 2 "set allow in" shallow INPUT_ALLOW=allow.json
expect "two files" 0 "no schema changes" shallow INPUT_OLD=schema/snapshot.json INPUT_NEW=schema/snapshot.json
exit $failed

#!/usr/bin/env bash
# Runs a real `goreleaser release` against a fake GitHub API on localhost, for a pre-release tag and a stable tag,
# in a temporary clone, so .goreleaser.yaml mistakes that only show at publish time fail here and not on a tag push.
# Usage: scripts/release-rehearsal.sh [config]   (default: .goreleaser.yaml). See docs/releases/README.md.
set -euo pipefail

VERSION=v2.20.3 # must match .github/workflows/release.yml
STABLE=v9.9.9
PRE=v9.9.9-rc.1

root=$(git rev-parse --show-toplevel)
cfg=${1:-$root/.goreleaser.yaml}
config=$(cd "$(dirname "$cfg")" && pwd -P)/$(basename "$cfg")
cd "$root"

grep -q "version: $VERSION" .github/workflows/release.yml ||
  { echo "release.yml uses another GoReleaser version than $VERSION: update VERSION here" >&2; exit 1; }
if grep -q '^github_urls:' "$config"; then
  echo "$config already sets github_urls; the rehearsal needs to point them at the fake API" >&2
  exit 1
fi

gr=${GORELEASER:-}
if [ -z "$gr" ]; then
  gr=$root/bin/goreleaser-$VERSION/goreleaser
  [ -x "$gr" ] || GOBIN=$(dirname "$gr") go install "github.com/goreleaser/goreleaser/v2@$VERSION"
fi
"$gr" --version | grep -Eq "GitVersion: +v?${VERSION#v}\$" ||
  { echo "$gr is not GoReleaser $VERSION" >&2; exit 1; }

work=$(mktemp -d "${TMPDIR:-/tmp}/release-rehearsal.XXXXXX")
api_pid=
cleanup() {
  [ -z "$api_pid" ] || { kill "$api_pid" && wait "$api_pid"; } 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

go build -o "$work/fakegithub" ./scripts/fakegithub
"$work/fakegithub" -addr-file "$work/addr" -out "$work/pushed" 2>"$work/api.log" &
api_pid=$!
for _ in $(seq 50); do [ -s "$work/addr" ] && break; sleep 0.1; done
api=$(cat "$work/addr")

# Only the copy points at the fake API; the real config is never edited.
{ cat "$config"; printf '\ngithub_urls:\n  api: %s/api/v3/\n  upload: %s/api/uploads/\n  download: %s\n' "$api" "$api" "$api"; } >"$work/goreleaser.yaml"

# Committed HEAD in a throwaway clone, so the tags never reach this repository.
git clone -q "$root" "$work/src"
git -C "$work/src" checkout -q --detach "$(git rev-parse HEAD)"
git -C "$work/src" remote set-url origin https://github.com/huntly-digital/plandillo.git

fail() {
  echo "--- fake GitHub API requests (rate_limit polls left out)" >&2
  grep -v rate_limit "$work/api.log" >&2 || true
  echo "FAIL: $*" >&2
  exit 1
}

release() {
  git -C "$work/src" -c user.name=rehearsal -c user.email=rehearsal@localhost tag -a -m "$1" "$1"
  echo "==> goreleaser release $1"
  # Dummy tokens; without MACOS_SIGN_P12 the notarize step is disabled by its own template, as in a fork.
  if ! (cd "$work/src" && env -u GITLAB_TOKEN -u GITEA_TOKEN -u MACOS_SIGN_P12 -u MACOS_SIGN_PASSWORD \
    -u MACOS_NOTARY_ISSUER_ID -u MACOS_NOTARY_KEY_ID -u MACOS_NOTARY_KEY \
    GITHUB_TOKEN=rehearsal-dummy HOMEBREW_TAP_GITHUB_TOKEN=rehearsal-dummy GORELEASER_CURRENT_TAG="$1" \
    "$gr" release --clean --skip=docker,sign --config "$work/goreleaser.yaml"); then
    fail "goreleaser release $1 failed with $config"
  fi
}

cask=$work/pushed/huntly-digital/homebrew-tap/Casks/plandillo-cli.rb

release "$PRE"
[ ! -e "$cask" ] || fail "$PRE pushed the cask to the tap; pre-releases must stay out of it"

release "$STABLE"
grep -q "version \"${STABLE#v}\"" "$cask" 2>/dev/null ||
  fail "$STABLE did not push a cask for ${STABLE#v} to huntly-digital/homebrew-tap"

grep committed "$work/api.log"
echo "OK: $PRE released without touching the tap; $STABLE released and pushed Casks/plandillo-cli.rb"

#!/usr/bin/env bash
# Publishes a filled package under one version, once. A version that is already there with the same files
# is reused, so that a run that stopped before the signature can be run again. A version with other files
# is never replaced (ginsys/shelly-manager#960).
#
# Usage: publish-package.sh <dir> <oci://repository> <version> <commit> <source-url>
# Prints <repository>@sha256:<digest>, the reference to sign.
set -euo pipefail

die() {
  echo "publish-package: $*" >&2
  exit 1
}

[ "$#" -eq 5 ] || die "usage: publish-package.sh <dir> <oci://repository> <version> <commit> <source-url>"
dir=$1 repository=$2 version=$3 commit=$4 source_url=$5
[[ $repository == oci://* ]] || die "not an oci:// repository: $repository"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# absent: the failed pull says that the version is not there. Any doubt means no push.
absent() {
  local log=$1 answer
  grep -qE 'MANIFEST_UNKNOWN|NAME_UNKNOWN' "$log" && return 0
  # ghcr.io can answer DENIED for a package that does not exist. That is believed only when the
  # packages API answers 404 for it too.
  grep -q 'DENIED' "$log" || return 1
  [[ $repository =~ ^oci://ghcr\.io/([^/]+)/(.+)$ ]] || return 1
  if answer=$(gh api "orgs/${BASH_REMATCH[1]}/packages/container/${BASH_REMATCH[2]//\//%2F}" 2>&1); then
    return 1
  fi
  [[ $answer == *'(HTTP 404)'* ]]
}

mkdir "$tmp/existing"
status=0
flux pull artifact "$repository:$version" --output "$tmp/existing" >"$tmp/pull.log" 2>&1 || status=$?
if [ "$status" -eq 0 ]; then
  diff -r "$dir" "$tmp/existing" >&2 ||
    die "$version is already published with other files, and a published version is never replaced"
  digest=$(sed -n 's/.*digest [^@ ]*@\(sha256:[0-9a-f]*\).*/\1/p' "$tmp/pull.log")
  echo "publish-package: $version is already there with the same files" >&2
else
  cat "$tmp/pull.log" >&2
  absent "$tmp/pull.log" || die "cannot tell whether $version is already published, so nothing is pushed"
  flux push artifact "$repository:$version" --path "$dir" --reproducible \
    --source "$source_url" --revision "$version@sha1:$commit" --output json >"$tmp/push.json"
  digest=$(jq -er .digest "$tmp/push.json")
fi
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "no digest for $version"
echo "${repository#oci://}@$digest"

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
  # Only an answer that says the version is not there leads to a push. ghcr.io gives the job's token
  # MANIFEST_UNKNOWN for a missing package and for a missing tag; DENIED is a doubt like any other.
  grep -qE 'MANIFEST_UNKNOWN|NAME_UNKNOWN' "$tmp/pull.log" ||
    die "cannot tell whether $version is already published, so nothing is pushed"
  flux push artifact "$repository:$version" --path "$dir" --reproducible \
    --source "$source_url" --revision "$version@sha1:$commit" --output json >"$tmp/push.json"
  digest=$(jq -er .digest "$tmp/push.json")
fi
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "no digest for $version"
echo "${repository#oci://}@$digest"

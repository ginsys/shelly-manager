#!/usr/bin/env bash
# Fills a copy of deploy/kubernetes with the version and the images of one release, and checks it.
# The release run and test/cluster make their packages with this one script (ginsys/shelly-manager#960).
#
# Usage: package-kubernetes.sh <source-dir> <out-dir> <version> <server-image> <agent-image>
# <out-dir> must not exist. Each image reference must hold a whole sha256 digest. PACKAGE_STAND_IN=1, for a
# dry run or a test, also accepts the all-zero stand-in digest and a reference with no digest.
set -euo pipefail

die() {
  echo "package-kubernetes: $*" >&2
  exit 1
}

[ "$#" -eq 5 ] || die "usage: package-kubernetes.sh <source-dir> <out-dir> <version> <server-image> <agent-image>"
source_dir=$1 out=$2 version=$3 server=$4 agent=$5

number='(0|[1-9][0-9]*)'
[[ $version =~ ^v$number\.$number\.$number(-(alpha|beta|rc)\.$number)?$ ]] ||
  die "version must be vX.Y.Z or vX.Y.Z-alpha|beta|rc.N, got '$version'"
zero="sha256:$(printf '0%.0s' {1..64})"
for image in "$server" "$agent"; do
  [[ $image =~ ^[A-Za-z0-9._:/@-]+$ ]] || die "not an image reference: '$image'"
  if [[ $image != *@* ]]; then
    [[ ${PACKAGE_STAND_IN:-} == 1 ]] || die "no digest: '$image'"
    continue
  fi
  [[ $image =~ @sha256:[0-9a-f]{64}$ ]] || die "not a whole sha256 digest: '$image'"
  [[ $image != *"@$zero" || ${PACKAGE_STAND_IN:-} == 1 ]] || die "stand-in digest outside a dry run: '$image'"
done
[ -d "$source_dir" ] || die "no such directory: $source_dir"
[ ! -e "$out" ] || die "$out already exists"
cp -R "$source_dir" "$out"

# replace <file> <old> <new>: <old> must be in <file> exactly once.
replace() {
  local file=$out/$1 old=$2 new=$3 content rest count
  [ -f "$file" ] || die "$1 is missing"
  content=$(cat "$file" && echo end) # the marker keeps the last newline
  content=${content%end}
  rest=${content//"$old"/}
  count=$(((${#content} - ${#rest}) / ${#old}))
  [ "$count" -eq 1 ] || die "$1 holds '$old' $count times, not once"
  printf '%s' "${content/"$old"/"$new"}" >"$file"
}

resource_set=install/resourceset.yaml
# shellcheck disable=SC2016 # $version and friends are the template's own variables
{
  replace "$resource_set" '<<- $version := "v0.0.0" >>' "<<- \$version := \"$version\" >>"
  replace "$resource_set" '<<- $serverImage := "ghcr.io/ginsys/shelly-manager:v0.0.0" >>' "<<- \$serverImage := \"$server\" >>"
  replace "$resource_set" '<<- $agentImage := "ghcr.io/ginsys/shelly-provisioner:v0.0.0" >>' "<<- \$agentImage := \"$agent\" >>"
}
replace base/deployment.yaml 'image: ghcr.io/ginsys/shelly-manager:v0.0.0' "image: $server"
replace restore-job.yaml 'image: ghcr.io/ginsys/shelly-manager:v0.0.0' "image: $server"

status=0
left=$(grep -rnF 'v0.0.0' "$out") || status=$?
case $status in
  0) die "placeholder v0.0.0 left in the package:"$'\n'"$left" ;;
  1) ;;
  *) die "could not search $out" ;;
esac

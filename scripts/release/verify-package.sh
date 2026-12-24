#!/usr/bin/env bash
# Checks a signature the way the ResourceSet asks Flux to: the issuer and the subject are read from
# install/resourceset.yaml, so this check and the installation cannot name different signers.
#
# Usage: verify-package.sh <repository:tag or repository@sha256:digest>
set -euo pipefail

die() {
  echo "verify-package: $*" >&2
  exit 1
}

[ "$#" -eq 1 ] || die "usage: verify-package.sh <repository:tag or repository@sha256:digest>"
resource_set=$(dirname "$0")/../../deploy/kubernetes/install/resourceset.yaml

# pattern <key>: the one single-quoted value of <key> in the ResourceSet.
pattern() {
  local value
  value=$(sed -n "s/^ *\(- \)\{0,1\}$1: '\(.*\)'\$/\2/p" "$resource_set")
  [[ -n $value && $value != *$'\n'* ]] || die "expected one $1 in $resource_set"
  printf '%s\n' "$value"
}

issuer=$(pattern issuer)
subject=$(pattern subject)
cosign verify --certificate-oidc-issuer-regexp "$issuer" --certificate-identity-regexp "$subject" "$1"

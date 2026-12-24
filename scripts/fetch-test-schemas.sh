#!/usr/bin/env bash
# Download the schema files the manifest tests check against. The tests dial nothing: they read this cache
# and check each file's sha256 again. internal/deploytest/testdata/schemas.sha256 is the one list of
# files, at fixed commits or release tags.
set -euo pipefail

list="$(dirname "$0")/../internal/deploytest/testdata/schemas.sha256"
cache="${TMPDIR:-/tmp}/shelly-manager-schemas"
install -d -m 700 "$cache"

has_sum() { echo "$1  $2" | sha256sum --check --status; }

while read -r sum url; do
	case "$sum" in '' | '#'*) continue ;; esac
	file="$cache/$sum"
	if [ -f "$file" ] && has_sum "$sum" "$file"; then
		continue
	fi
	curl --fail --silent --show-error --location --retry 3 --output "$file.part" "$url"
	if ! has_sum "$sum" "$file.part"; then
		echo "$url is not the pinned file" >&2
		exit 1
	fi
	mv "$file.part" "$file"
done <"$list"

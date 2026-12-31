#!/bin/sh
# Replace the pinned copy of the conformance suite under conformance/.
#
#   scripts/sync-conformance.sh [ref]
#
# ref is a tag or a commit of the suite repository; the default is the ref in
# conformance/VERSION. Replaces conformance/cases, conformance/environments.yaml,
# conformance/fixtures and conformance/SPEC.md, and writes the ref to
# conformance/VERSION. SPEC.md is copied for the tests that check data taken
# from it (conformance/reserved_words_test.go).
# conformance/gaps.yaml is never touched.
#
# CONFORMANCE_REPO overrides where the suite is fetched from.
set -eu

repo=${CONFORMANCE_REPO:-https://github.com/SPANDigital/cel2sql-conformance.git}
dest=$(cd "$(dirname "$0")/.." && pwd)/conformance
ref=${1:-$(cat "$dest/VERSION")}
[ -n "$ref" ] || { echo "sync-conformance: no ref given and $dest/VERSION is empty" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Fetching one ref works for a tag and for a full commit hash alike.
git init -q "$tmp/suite"
git -C "$tmp/suite" fetch -q --depth 1 "$repo" "$ref"
git -C "$tmp/suite" checkout -q FETCH_HEAD

for path in cases environments.yaml fixtures SPEC.md; do
	[ -e "$tmp/suite/$path" ] || { echo "sync-conformance: $path is missing at $ref" >&2; exit 1; }
done
for path in cases environments.yaml fixtures SPEC.md; do
	rm -rf "${dest:?}/$path"
	cp -R "$tmp/suite/$path" "$dest/$path"
done
printf '%s\n' "$ref" > "$dest/VERSION"

echo "conformance suite synced to $ref ($(git -C "$tmp/suite" rev-parse HEAD))"

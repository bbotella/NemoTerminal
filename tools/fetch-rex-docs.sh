#!/bin/sh
# Fetch the public Rex documentation for local study. The files are kept out of
# git (see .gitignore): they belong to Superlogical and are not redistributed.
# The snapshot the specs were written against is pinned in
# testdata/rex/DOCS.sha256; a mismatch means the docs changed since then.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
dir="$root/research/docs"
mkdir -p "$dir"
for f in llms.txt llms-full.txt; do
  curl -fsSL "https://www.superlogical.com/rex/docs/$f" -o "$dir/$f"
done
if (cd "$dir" && grep -v '^#' "$root/testdata/rex/DOCS.sha256" | shasum -a 256 -c -s); then
  echo "Saved to $dir (matches the pinned snapshot)"
else
  echo "WARNING: the docs differ from the pinned snapshot. New hashes:" >&2
  (cd "$dir" && shasum -a 256 llms.txt llms-full.txt) >&2
  exit 1
fi

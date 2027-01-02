#!/bin/sh
# Fetch the public Rex documentation for local study. The files are kept out of
# git (see .gitignore): they belong to Superlogical and are not redistributed.
# The snapshot the specs were written against is pinned in
# testdata/rex/DOCS.sha256. The files are downloaded to a temporary directory
# and moved into research/docs only when every hash matches, so a changed
# upstream never overwrites the pinned local copy; on a mismatch the new
# files are kept as *.new next to it for review.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
dir="$root/research/docs"
mkdir -p "$dir"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/rex-docs.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT INT TERM
for f in llms.txt llms-full.txt; do
  curl -fsSL "https://www.superlogical.com/rex/docs/preview/$f" -o "$tmp/$f"
done
if (cd "$tmp" && grep -v '^#' "$root/testdata/rex/DOCS.sha256" | shasum -a 256 -c -s); then
  for f in llms.txt llms-full.txt; do
    mv -f "$tmp/$f" "$dir/$f"
  done
  echo "Saved to $dir (matches the pinned snapshot)"
else
  echo "WARNING: the docs differ from the pinned snapshot; $dir was left unchanged." >&2
  echo "New hashes:" >&2
  (cd "$tmp" && shasum -a 256 llms.txt llms-full.txt) >&2
  for f in llms.txt llms-full.txt; do
    mv -f "$tmp/$f" "$dir/$f.new"
  done
  echo "The new files were saved as $dir/*.new for review." >&2
  exit 1
fi

#!/bin/sh
# Fetch the public Rex documentation for local study. The files are kept out of
# git (see .gitignore): they belong to Superlogical and are not redistributed.
set -eu
dir="$(cd "$(dirname "$0")/.." && pwd)/research/docs"
mkdir -p "$dir"
for f in llms.txt llms-full.txt; do
  curl -fsSL "https://www.superlogical.com/rex/docs/$f" -o "$dir/$f"
done
echo "Saved to $dir"

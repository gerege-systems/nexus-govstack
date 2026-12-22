#!/bin/sh
# Makes a building block from apps/sample: apps/new-block.sh messaging
# What to do with it next is in docs/BLOCKS.md.
set -eu
name=${1:-}
case $name in
  '' | *[!a-z0-9]* | [0-9]*) echo "usage: apps/new-block.sh NAME   (lower-case letters and digits)" >&2; exit 2 ;;
esac
cd "$(dirname "$0")"
[ ! -e "$name" ] || { echo "apps/$name is there already" >&2; exit 1; }
title=$(printf %s "$name" | cut -c1 | tr '[:lower:]' '[:upper:]')$(printf %s "$name" | cut -c2-)
mkdir "$name"
(cd sample && find . -type f) | while read -r file; do
  to=$name/$(printf %s "$file" | sed "s/sample/$name/g")
  mkdir -p "$(dirname "$to")"
  sed -e "s/sample/$name/g" -e "s/Sample/$title/g" "sample/$file" > "$to"
done
echo "apps/$name"

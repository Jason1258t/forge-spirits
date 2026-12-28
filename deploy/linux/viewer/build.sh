#!/bin/sh
# Stage the same artwork and fonts as the panel without vendoring duplicates.
set -eu
out=${1:?output path required}
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp -R web *.go go.mod "$tmp/"
ui=../../../frontend
fonts="$ui/node_modules/@fontsource-variable/manrope"
cp "$ui/public/spirit.svg" "$ui/src/sky.svg" "$tmp/web/"
cp "$fonts/files/manrope-latin-wght-normal.woff2" "$tmp/web/manrope.woff2"
cp "$fonts/files/manrope-cyrillic-wght-normal.woff2" "$tmp/web/cyrillic.woff2"
cp "$fonts/LICENSE" "$tmp/web/manrope.txt"
(cd "$tmp" && CGO_ENABLED=0 GOOS=${GOOS:-linux} GOARCH=${GOARCH:-amd64} go build -trimpath -o "$out" .)

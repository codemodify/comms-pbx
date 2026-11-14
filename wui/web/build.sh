#!/bin/sh
# Builds the web UI's page into ../../internal/wui/frontend, which pbx-wui
# embeds: index.html and app.css as they are, src/main.ts bundled into
# app.js. Needs tsc and esbuild; goframework's TypeScript client is taken
# from the workspace ($GOFRAMEWORK, by default ~/go/src/goframework.io)
# until it is published. src/pbxapi.ts is generated from the Go API:
# go generate ./pbxapi.
set -eu
cd "$(dirname "$0")"
GOFRAMEWORK="${GOFRAMEWORK:-$HOME/go/src/goframework.io}"
client="$GOFRAMEWORK/app-client-typescript/src/index.ts"
[ -f "$client" ] || { echo "build.sh: no $client (set GOFRAMEWORK)" >&2; exit 1; }
out=../../internal/wui/frontend
mkdir -p "$out"
rm -f "$out/app.js.map"
tsc -p tsconfig.json
# No --sourcemap: the shipped page carries no source map.
esbuild src/main.ts --bundle --format=esm --target=es2022 \
	--alias:app-client-typescript="$client" \
	--minify \
	--outfile="$out/app.js"
cp index.html app.css "$out/"

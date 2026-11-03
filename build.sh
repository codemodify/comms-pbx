#!/bin/sh
# Builds pbxd, pbxctl and the UIs into bin/, against the goframework
# workspace (go.work, written by goframework.io's tools/app-workspace.py),
# offline. ./build.sh web builds the web UI's page first (tsc, esbuild),
# which pbxd embeds.
set -eu
cd "$(dirname "$0")"
[ "${1:-}" = web ] && ./wui/web/build.sh
export GOPROXY=off
go build -o bin/pbxd ./daemon
go build -o bin/pbxctl ./ctl
go build -o bin/pbx-tui ./tui
go build -o bin/pbx-gui ./gui
ls -la bin

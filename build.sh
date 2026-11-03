#!/bin/sh
# Builds pbxd, pbxctl and the UIs into bin/, against the goframework
# workspace (go.work, written by goframework.io's tools/app-workspace.py),
# offline.
set -eu
cd "$(dirname "$0")"
export GOPROXY=off
go build -o bin/pbxd ./daemon
go build -o bin/pbxctl ./ctl
go build -o bin/pbx-tui ./tui
ls -la bin

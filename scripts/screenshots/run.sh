#!/usr/bin/env sh
# Takes the README screenshots into docs/images/ from the running stack.
#
#   docker compose --profile observability up -d --build   # the app and Grafana
#   scripts/screenshots/run.sh
#
# The browser runs in the official Playwright image (the version must match
# package.json), so nothing is installed on the host and WebGL is drawn on
# the CPU (SwiftShader), never on a GPU.
set -eu
export MSYS_NO_PATHCONV=1 # Git Bash: leave the Docker paths alone
cd "$(dirname "$0")/../.."
VERSION=1.66.0
REPO=$(pwd -W 2>/dev/null || pwd) # pwd -W: the Windows path under Git Bash
docker run --rm --ipc=host \
  --add-host=host.docker.internal:host-gateway \
  -v "$REPO:/repo" -w /tmp/shots \
  "mcr.microsoft.com/playwright:v$VERSION-noble" \
  sh -c "cp /repo/scripts/screenshots/package.json /repo/scripts/screenshots/shoot.mjs . \
    && npm install --silent --no-audit --no-fund \
    && node shoot.mjs"

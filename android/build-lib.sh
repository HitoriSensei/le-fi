#!/bin/sh
# Builds android/app/libs/lefi.aar from the Go code. Needs Go, a JDK and the
# Android SDK with the NDK (ANDROID_HOME).
# Usage: build-lib.sh [gomobile targets], by default the ones we release.
set -e
cd "$(dirname "$0")/.."
TARGETS="${1:-android/arm64,android/arm}"

# gomobile runs gobind from PATH. Both come in the version from go.mod.
TOOLS="$PWD/android/build/tools"
GOBIN="$TOOLS" go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
mkdir -p android/app/libs
# Android doesn't let apps list network interfaces the way Go does it, so
# pion uses wlynxg/anet for that, which needs -checklinkname=0.
PATH="$TOOLS:$PATH" "$TOOLS/gomobile" bind -target "$TARGETS" -androidapi 29 \
  -javapkg io.github.hitorisensei.lefi.go -trimpath -ldflags="-s -w -checklinkname=0" \
  -o android/app/libs/lefi.aar ./mobile

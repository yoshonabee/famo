#!/bin/sh
# Builds bin/Famo.app. Optional environment variables:
#
#   ARCH                     arm64, amd64, or universal (default: host)
#   FAMO_VERSION             CFBundleShortVersionString (default: Info.plist)
#   FAMO_BUILD_NUMBER        CFBundleVersion, compared by the updater
#                            (default: FAMO_VERSION when set, else Info.plist)
#   FAMO_BUNDLE_ID           CFBundleIdentifier (default: Info.plist)
#   FAMO_UPDATE_FEED_URL     Sparkle appcast URL (SUFeedURL)
#   FAMO_UPDATE_PUBLIC_KEY   Sparkle EdDSA public key (SUPublicEDKey)
#   FAMO_CODESIGN_IDENTITY   codesign identity (default: "-", ad-hoc)
#   SPARKLE_DIR              unpacked Sparkle distribution to use instead of
#                            downloading the pinned release
#
# Software updates are enabled only when both FAMO_UPDATE_FEED_URL and
# FAMO_UPDATE_PUBLIC_KEY are set. Then Sparkle.framework is bundled. Without
# them the app is built without an updater.
set -eu

cd "$(dirname "$0")/.."
if [ "$(uname -s)" != Darwin ]; then
  echo 'macOS desktop builds require macOS and Xcode Command Line Tools.' >&2
  exit 1
fi

arch=${ARCH:-$(go env GOARCH)}
case "$arch" in arm64|amd64|universal) ;; *) echo "Unsupported ARCH: $arch" >&2; exit 1 ;; esac

feed_url=${FAMO_UPDATE_FEED_URL:-}
public_key=${FAMO_UPDATE_PUBLIC_KEY:-}
if [ -n "$feed_url" ] && [ -z "$public_key" ] || [ -z "$feed_url" ] && [ -n "$public_key" ]; then
  echo 'Set both FAMO_UPDATE_FEED_URL and FAMO_UPDATE_PUBLIC_KEY to enable updates, or neither.' >&2
  exit 1
fi
identity=${FAMO_CODESIGN_IDENTITY:--}

bundle=bin/Famo.app
rm -rf "$bundle"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"
plist="$bundle/Contents/Info.plist"
cp build/macos/Info.plist "$plist"
cp build/macos/famo.icns "$bundle/Contents/Resources/famo.icns"

plist_set() {
  /usr/libexec/PlistBuddy -c "Delete :$1" "$plist" >/dev/null 2>&1 || true
  /usr/libexec/PlistBuddy -c "Add :$1 $2 $3" "$plist"
}
if [ -n "${FAMO_VERSION:-}" ]; then
  plist_set CFBundleShortVersionString string "$FAMO_VERSION"
  plist_set CFBundleVersion string "${FAMO_BUILD_NUMBER:-$FAMO_VERSION}"
elif [ -n "${FAMO_BUILD_NUMBER:-}" ]; then
  plist_set CFBundleVersion string "$FAMO_BUILD_NUMBER"
fi
if [ -n "${FAMO_BUNDLE_ID:-}" ]; then
  plist_set CFBundleIdentifier string "$FAMO_BUNDLE_ID"
fi
if [ -n "$feed_url" ]; then
  plist_set SUFeedURL string "$feed_url"
  plist_set SUPublicEDKey string "$public_key"
  # Check automatically without Sparkle's permission prompt; users can turn
  # this off in Settings.
  plist_set SUEnableAutomaticChecks bool true
  if [ -n "${SPARKLE_DIR:-}" ]; then
    sparkle=$SPARKLE_DIR
  else
    sparkle=$(sh scripts/fetch-sparkle.sh)
  fi
  mkdir -p "$bundle/Contents/Frameworks"
  ditto "$sparkle/Sparkle.framework" "$bundle/Contents/Frameworks/Sparkle.framework"
  # The XPC services are only needed by sandboxed apps.
  rm -rf "$bundle/Contents/Frameworks/Sparkle.framework/Versions/B/XPCServices" \
    "$bundle/Contents/Frameworks/Sparkle.framework/XPCServices"
fi
plutil -lint "$plist" >/dev/null

export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.3
export CGO_CFLAGS="${CGO_CFLAGS:-} -mmacosx-version-min=13.3"
export CGO_LDFLAGS="${CGO_LDFLAGS:-} -mmacosx-version-min=13.3"
# Some CLT installations leave SDK header symlinks here. Treat them as system
# headers so clang does not turn SDK nullability warnings into cgo errors.
if [ -L /usr/local/include/stdlib.h ]; then
  export CGO_CPPFLAGS="${CGO_CPPFLAGS:-} -isystem /usr/local/include"
fi
tags="production${EXTRA_TAGS:+,$EXTRA_TAGS}"
build_binary() {
  GOARCH="$1" go build -tags "$tags" -trimpath -ldflags='-s -w' -o "$2" ./cmd/famo-desktop
}
build_agent() {
  CGO_ENABLED=0 GOARCH="$1" go build -trimpath -ldflags='-s -w' -o "$2" ./cmd/famo-agent
}
if [ "$arch" = universal ]; then
  build_binary arm64 bin/famo-desktop-arm64
  build_binary amd64 bin/famo-desktop-amd64
  lipo -create bin/famo-desktop-arm64 bin/famo-desktop-amd64 -output "$bundle/Contents/MacOS/famo-desktop"
  rm bin/famo-desktop-arm64 bin/famo-desktop-amd64
  build_agent arm64 bin/famo-agent-arm64
  build_agent amd64 bin/famo-agent-amd64
  lipo -create bin/famo-agent-arm64 bin/famo-agent-amd64 -output "$bundle/Contents/MacOS/famo-agent"
  rm bin/famo-agent-arm64 bin/famo-agent-amd64
else
  build_binary "$arch" "$bundle/Contents/MacOS/famo-desktop"
  build_agent "$arch" "$bundle/Contents/MacOS/famo-agent"
fi

# Sign nested code from the inside out. A Developer ID identity also enables
# the hardened runtime and a secure timestamp, which notarization requires.
sign() {
  if [ "$identity" = - ]; then
    codesign --force --sign - "$@"
  else
    codesign --force --sign "$identity" --options runtime --timestamp "$@"
  fi
}
sign "$bundle/Contents/MacOS/famo-agent"
framework="$bundle/Contents/Frameworks/Sparkle.framework"
if [ -d "$framework" ]; then
  sign "$framework/Versions/B/Autoupdate"
  sign "$framework/Versions/B/Updater.app"
  sign "$framework"
fi
sign "$bundle"
codesign --verify --deep --strict "$bundle"
if [ -n "$feed_url" ]; then
  echo "Built $bundle ($arch, updates from $feed_url)"
else
  echo "Built $bundle ($arch, updates disabled)"
fi

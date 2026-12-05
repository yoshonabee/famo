#!/bin/sh
# Packages bin/Famo.app into bin/dist/Famo-<version>.zip (the update archive)
# and bin/dist/Famo-<version>.dmg (for first installs).
#
#   FAMO_CODESIGN_IDENTITY   signs the disk image when set to a real identity
set -eu

cd "$(dirname "$0")/.."
bundle=bin/Famo.app
if [ ! -d "$bundle" ]; then
  echo "Missing $bundle. Run make desktop first." >&2
  exit 1
fi
version=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$bundle/Contents/Info.plist")
out=bin/dist
mkdir -p "$out"
zip="$out/Famo-$version.zip"
dmg="$out/Famo-$version.dmg"
rm -f "$zip" "$dmg"

# ditto preserves the symlinks and extended attributes a signed bundle needs.
ditto -c -k --sequesterRsrc --keepParent "$bundle" "$zip"

staging=$(mktemp -d)
trap 'rm -rf "$staging"' EXIT
ditto "$bundle" "$staging/Famo.app"
ln -s /Applications "$staging/Applications"
hdiutil create -quiet -volname Famo -srcfolder "$staging" -fs HFS+ -format UDZO -ov "$dmg"
identity=${FAMO_CODESIGN_IDENTITY:--}
if [ "$identity" != - ]; then
  codesign --force --sign "$identity" --timestamp "$dmg"
fi
echo "$zip"
echo "$dmg"

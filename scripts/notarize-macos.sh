#!/bin/sh
# Submits a .zip, .dmg, or .app to Apple's notary service and staples the
# ticket. Uses an App Store Connect API key:
#
#   APPLE_API_KEY_PATH    path to the AuthKey_<id>.p8 file
#   APPLE_API_KEY_ID      key ID
#   APPLE_API_ISSUER_ID   issuer ID
#
# Usage: notarize-macos.sh <file-to-submit> [<path-to-staple>...]
# A .app is zipped for submission. Paths to staple default to the submitted
# file when it is a .dmg or .app.
set -eu

if [ $# -lt 1 ]; then
  echo "Usage: $0 <file-to-submit> [<path-to-staple>...]" >&2
  exit 1
fi
: "${APPLE_API_KEY_PATH:?}" "${APPLE_API_KEY_ID:?}" "${APPLE_API_ISSUER_ID:?}"

target=$1
shift
submit=$target
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
case "$target" in
  *.app)
    submit="$tmp/$(basename "$target" .app).zip"
    ditto -c -k --sequesterRsrc --keepParent "$target" "$submit"
    ;;
esac
if [ $# -eq 0 ]; then
  case "$target" in *.app|*.dmg) set -- "$target" ;; esac
fi

xcrun notarytool submit "$submit" --wait --timeout 1h \
  --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER_ID" \
  --output-format json > "$tmp/result.json" || {
  cat "$tmp/result.json" >&2 || true
  exit 1
}
cat "$tmp/result.json"
status=$(plutil -extract status raw "$tmp/result.json")
if [ "$status" != Accepted ]; then
  id=$(plutil -extract id raw "$tmp/result.json")
  xcrun notarytool log "$id" \
    --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER_ID" >&2 || true
  exit 1
fi
for path in "$@"; do
  xcrun stapler staple "$path"
done

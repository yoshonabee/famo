#!/bin/sh
# Downloads the pinned Sparkle release, verifies its checksum, and prints the
# unpacked directory. It contains Sparkle.framework and bin/ (sign_update,
# generate_appcast, generate_keys).
set -eu

cd "$(dirname "$0")/.."
version=2.10.1
sha256=1a856d2a9edb8e628de88121d7be04cf0e2167f8641650b78fca00b14244cf27

dir="bin/.cache/sparkle-$version"
if [ ! -d "$dir/Sparkle.framework" ]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL -o "$tmp/sparkle.tar.xz" \
    "https://github.com/sparkle-project/Sparkle/releases/download/$version/Sparkle-$version.tar.xz"
  echo "$sha256  $tmp/sparkle.tar.xz" | shasum -a 256 -c - >&2
  mkdir -p "$tmp/unpacked"
  tar -xf "$tmp/sparkle.tar.xz" -C "$tmp/unpacked"
  mkdir -p "$(dirname "$dir")"
  rm -rf "$dir"
  mv "$tmp/unpacked" "$dir"
fi
echo "$PWD/$dir"

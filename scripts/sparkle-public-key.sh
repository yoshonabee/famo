#!/bin/sh
# Reads a Sparkle EdDSA private key (the base64 seed that
# `generate_keys -x` exports) on standard input and prints the matching
# SUPublicEDKey value.
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tr -d ' \n\r' | base64 -D > "$tmp/seed"
if [ "$(wc -c < "$tmp/seed" | tr -d ' ')" != 32 ]; then
  echo 'Expected a base64-encoded 32-byte Ed25519 private key.' >&2
  exit 1
fi
# Wrap the seed in a PKCS#8 header so OpenSSL can derive the public key.
{ printf '\060\056\002\001\000\060\005\006\003\053\145\160\004\042\004\040'; cat "$tmp/seed"; } > "$tmp/key.der"
openssl pkey -inform DER -in "$tmp/key.der" -pubout -outform DER | tail -c 32 | base64

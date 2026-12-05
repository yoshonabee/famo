#!/bin/sh
# Prints linker flags that configure the optional diagnostics sinks at build
# time. Nothing is read from the repository: with no environment variables set,
# the binary has no remote sink and makes no diagnostics network calls.
#
#   FAMO_CRASH_DSN        Sentry-compatible DSN for crash reports
#   FAMO_STATS_ENDPOINT   HTTPS URL that receives usage statistics
#   FAMO_VERSION          version string attached to reports
set -eu
pkg=famo/internal/diagnostics
flags=
[ -z "${FAMO_CRASH_DSN:-}" ] || flags="$flags -X $pkg.CrashDSN=$FAMO_CRASH_DSN"
[ -z "${FAMO_STATS_ENDPOINT:-}" ] || flags="$flags -X $pkg.StatsEndpoint=$FAMO_STATS_ENDPOINT"
[ -z "${FAMO_VERSION:-}" ] || flags="$flags -X $pkg.Version=$FAMO_VERSION"
printf '%s' "$flags"

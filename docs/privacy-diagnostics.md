# Diagnostics and privacy

Famo can record crashes and, if you choose, share anonymous usage statistics.
This page lists exactly what happens. The code is in `internal/diagnostics/`.

## Summary

- Nothing is sent by default. Crash reports and usage statistics are two
  separate options in **Settings → General → Diagnostics and privacy**, and both
  are off until you turn them on.
- A build of Famo only *can* send data when its builder configured a remote
  destination at build time. Builds made from this repository with no
  configuration (the default for `make build`) contain no destination and make
  no diagnostics network requests, whatever the settings say. In that case the
  options are shown disabled.
- Crash details are always written to a local log on your machine. That needs no
  consent because it never leaves your computer.
- Your tasks, notes, links, Project and Board names, and e-mail addresses are
  never included.

## Local crash log (always on, never sent by itself)

When Famo hits a panic, or the web UI reports an unhandled error or promise
rejection, a short entry is appended to `crash.log` in a folder next to the
database, named after it (`famo.db` becomes `famo-diagnostics/`). The log is
rotated at 256 KiB and keeps three older files, so it uses at most about 1 MiB.
You can read or delete it at any time. Each entry contains:

- time, kind (`panic` or `frontend_error`), whether the crash was fatal, Famo
  version, OS and CPU architecture;
- the error type, its message, and a stack trace.

Before anything is written, your home directory in paths is replaced by `~`,
e-mail addresses are replaced by `<email>`, and URLs are replaced by `<url>`
(stack frames of the bundled web UI keep only the script file name). Entries are
length-limited. The local log keeps the error message text otherwise as written,
and in rare cases an error message could quote text you typed. That is why the
log is never uploaded: the report described below removes quoted text first.

The same folder holds `settings.json` with your two choices and your install ID.
It is not synced to other devices.

## Crash reports (optional, off by default)

If the build has a crash destination **and** you turn on "Send anonymous crash
reports", each crash is also sent as one report. A report contains only:

| Field | Example |
| --- | --- |
| Error type | `runtime.boundsError`, `TypeError` |
| Error message | Only for Go runtime errors (such as an index out of range) and for web UI errors. Quoted text, e-mail addresses, URLs and home directory paths are removed. For any other Go panic value, the message is not sent at all, only its type. |
| Stack trace | Function names and `~`-scrubbed source paths with line numbers |
| Severity | `fatal` or `error` |
| Famo version, OS, OS version, CPU architecture | `0.1.0`, `darwin`, `15.1`, `arm64` |
| Time | when the crash happened |

A crash report carries **no install ID**, no user name, no host name, no
request data, and no breadcrumbs. It is sent as a Sentry-compatible envelope by
a small built-in HTTP client; no vendor SDK is included. The receiving server
sees the IP address of the connection, as any web server does. The operator of
the destination should disable IP storage there.

## Usage statistics (optional, off by default)

If the build has a statistics destination **and** you turn on "Share anonymous
usage statistics", Famo counts a fixed list of events in memory and uploads the
counters about once an hour and when it quits. Nothing is recorded or stored
while the option is off.

The complete list of events:

| Event | Counted when |
| --- | --- |
| `app_launched` | Famo starts |
| `task_created` | a task is created |
| `project_created` | a Project is created |
| `board_created` | a Board is created |
| `agent_write` | a write request (any method other than GET, HEAD or OPTIONS) to the local Agent API succeeds |

Counts are reduced to ranges before they are sent: `1`, `2-5`, `6-20`, `21-100`
or `>100`. The upload is one JSON object:

```json
{
  "install_id": "3f0c9e3a5b7d4e1f8a2b6c4d9e0f1a2b",
  "app_version": "0.1.0",
  "os": "darwin",
  "os_version": "15.1",
  "arch": "arm64",
  "events": { "app_launched": "1", "task_created": "6-20" }
}
```

The events are counted from the HTTP method, path and status code of the
request only. Titles, notes, names and other content are never read.
`agent_write` only shows how many installs use an agent at all; it does not
record which agent, which command, or what was written.

### Install ID

The install ID is a random 128-bit value that is created when you turn
statistics on. It is not derived from your hardware, account or any file. It
exists only while the option is on: turning statistics off deletes it. You can
replace it at any time with "Reset install ID" in Settings.

## First-run notice

Only a build that has a remote destination shows a one-time notice that
explains the two options and links to Settings. Dismissing it, or changing
either option, marks it as seen. It never turns anything on.

## Turning it all off

Leave both options off (the default), or turn them off later. To also remove the
local data, delete the `famo-diagnostics` folder next to the database while
Famo is not running.

## For people who build Famo

Remote destinations are chosen at build time and are never stored in the
repository. Set these environment variables when running `make build` or
`make desktop`:

| Variable | Meaning |
| --- | --- |
| `FAMO_CRASH_DSN` | Sentry-compatible DSN (`https://<key>@<host>/<project>`) for crash reports |
| `FAMO_STATS_ENDPOINT` | HTTPS URL that accepts the JSON object above with `POST` |
| `FAMO_VERSION` | Version string attached to reports. `make build` defaults to `git describe --tags --always --dirty`; the desktop build defaults to the one in `Info.plist` |

They become `-ldflags -X` settings of `famo/internal/diagnostics`
(`CrashDSN`, `StatsEndpoint`, `Version`); see `scripts/diagnostics-ldflags.sh`.
Only `https` destinations are accepted (plain `http` only for loopback
addresses, for testing). Leaving a variable unset means no destination for that
category.

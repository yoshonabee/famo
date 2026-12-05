// Package diagnostics implements crash reporting and opt-in anonymous usage
// statistics.
//
// By default nothing leaves the machine: crashes are written to a rotated,
// size-capped log in a directory beside the database. A binary built with a
// crash DSN and/or a statistics endpoint (see config.go) can additionally send
// data to those sinks, but only for the categories the user switched on in
// Settings. Both categories are off by default. See
// docs/privacy-diagnostics.md for the exact payloads.
package diagnostics

package diagnostics

// Build-time configuration. Release builders may set these with
// -ldflags "-X famo/internal/diagnostics.CrashDSN=... ". They are empty in the
// repository, and an empty value means "no remote sink": no network calls are
// made for that category.
var (
	// CrashDSN is a Sentry-compatible DSN (https://<key>@<host>/<project>).
	CrashDSN string
	// StatsEndpoint is an HTTPS URL that receives usage statistics as JSON.
	StatsEndpoint string
	// Version is the app version attached to reports.
	Version = "dev"
)

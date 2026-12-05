package diagnostics

import (
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	emailPattern  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	urlPattern    = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s"'<>)\]]+`)
	assetPattern  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^/\s"'<>)\]]+(/assets/[A-Za-z0-9_.\-]+\.(?:js|css|mjs))(?:\?[^\s:)]*)?`)
	userPathRE    = regexp.MustCompile(`(/Users/|/home/)[^/\s:"')]+`)
	winPathRE     = regexp.MustCompile(`(?i)[A-Z]:\\Users\\[^\\\s:"')]+`)
	quotedPattern = regexp.MustCompile(`"[^"\n]*"|'[^'\n]*'|` + "`[^`\n]*`")
)

// ScrubText removes the personal data a diagnostic string might carry: e-mail
// addresses, URLs, and the user's home directory (replaced by ~).
func ScrubText(s string) string {
	s = scrubHome(s)
	s = emailPattern.ReplaceAllString(s, "<email>")
	s = urlPattern.ReplaceAllString(s, "<url>")
	return s
}

// ScrubMessage is ScrubText plus removal of quoted fragments. Error messages
// are where user-entered text (a task title in a failed query, say) could leak,
// so quoted strings are dropped from anything sent to a remote sink.
func ScrubMessage(s string) string {
	s = ScrubText(s)
	return quotedPattern.ReplaceAllString(s, "<str>")
}

// ScrubStack scrubs a stack trace. Bundled frontend frames keep only the asset
// file name (their origin is a loopback address); every other URL is removed.
func ScrubStack(s string) string {
	s = assetPattern.ReplaceAllString(s, "$1")
	return ScrubText(s)
}

func scrubHome(s string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home, "~")
	}
	s = userPathRE.ReplaceAllString(s, "~")
	return winPathRE.ReplaceAllString(s, "~")
}

// Truncate limits s to max bytes without splitting a UTF-8 sequence.
func Truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

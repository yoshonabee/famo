package importer

import (
	"regexp"
	"strings"
	"time"
)

var recurringPattern = regexp.MustCompile(`(?i)\b(every|ev|daily|weekly|monthly|yearly|annually|weekdays?|workdays?)\b|每`)

var dateOnlyLayouts = []string{
	"2006-01-02", "2006/01/02", "2006-1-2", "2006/1/2",
	"Jan 2 2006", "Jan 2, 2006", "2 Jan 2006", "January 2 2006", "January 2, 2006", "2 January 2006",
}

var timeSuffixes = []string{" 15:04", " 15:04:05", " 3:04pm", " 3:04PM", " 3:04 pm", " 3:04 PM", " 3pm", " 3PM", " 3 pm", " 3 PM"}

type parsedDate struct {
	Date      string // YYYY-MM-DD when the text is an absolute date
	Time      string // HH:MM when a time of day was present
	Recurring bool
}

// parseDate recognizes absolute dates, optionally with a time of day. Anything
// else, including recurring and natural-language dates, is left to the caller
// as text.
func parseDate(raw string) (parsedDate, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedDate{}, false
	}
	if recurringPattern.MatchString(raw) {
		return parsedDate{Recurring: true}, false
	}
	for _, layout := range dateOnlyLayouts {
		if t, err := time.Parse(layout, raw); err == nil && t.Year() >= 1 {
			return parsedDate{Date: t.Format(time.DateOnly)}, true
		}
		for _, suffix := range timeSuffixes {
			if t, err := time.Parse(layout+suffix, raw); err == nil && t.Year() >= 1 {
				return parsedDate{Date: t.Format(time.DateOnly), Time: t.Format("15:04")}, true
			}
		}
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(layout, raw); err == nil && t.Year() >= 1 {
			return parsedDate{Date: t.Format(time.DateOnly), Time: t.Format("15:04")}, true
		}
	}
	return parsedDate{}, false
}

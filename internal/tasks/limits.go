package tasks

import (
	"fmt"
	"unicode/utf8"
)

// Field limits shared with the sync Worker. The canonical values live in the
// "limits" section of sync/protocol-v1.json; a test keeps these in step.
// String lengths count Unicode code points.
const (
	MaxTitleLength       = 500
	MaxDescriptionLength = 50000
	MaxLinks             = 100
	MaxLinkURLLength     = 4096
	MaxProjectNameLength = 80
	MaxBoardNameLength   = 80
)

// LimitError reports a field that exceeds a shared limit. Its field names match
// the protocol's error response.
type LimitError struct {
	Field string
	Limit int
}

func (e *LimitError) Error() string {
	switch e.Field {
	case "title":
		return fmt.Sprintf("任務名稱最多 %d 個字", e.Limit)
	case "description":
		return fmt.Sprintf("任務說明最多 %d 個字", e.Limit)
	case "links":
		return fmt.Sprintf("每個任務最多 %d 個連結", e.Limit)
	case "link_url":
		return fmt.Sprintf("連結網址最多 %d 個字元", e.Limit)
	case "project_name":
		return fmt.Sprintf("Project 名稱最多 %d 個字元", e.Limit)
	case "board_name":
		return fmt.Sprintf("Board 名稱最多 %d 個字元", e.Limit)
	}
	return fmt.Sprintf("%s exceeds the limit of %d", e.Field, e.Limit)
}

// CheckTaskLimits reports the first field of t that exceeds a shared limit.
func CheckTaskLimits(t Task) error {
	return checkTaskLimits(t, nil)
}

// checkTaskLimits ignores fields that were already over a limit in before and
// did not change or grow, so older oversized tasks remain editable locally.
func checkTaskLimits(t Task, before *Task) error {
	if utf8.RuneCountInString(t.Title) > MaxTitleLength && (before == nil || before.Title != t.Title) {
		return &LimitError{Field: "title", Limit: MaxTitleLength}
	}
	if utf8.RuneCountInString(t.Description) > MaxDescriptionLength && (before == nil || before.Description != t.Description) {
		return &LimitError{Field: "description", Limit: MaxDescriptionLength}
	}
	if len(t.Links) > MaxLinks && (before == nil || len(t.Links) > len(before.Links)) {
		return &LimitError{Field: "links", Limit: MaxLinks}
	}
	known := map[string]bool{}
	if before != nil {
		for _, link := range before.Links {
			known[link.URL] = true
		}
	}
	for _, link := range t.Links {
		if utf8.RuneCountInString(link.URL) > MaxLinkURLLength && !known[link.URL] {
			return &LimitError{Field: "link_url", Limit: MaxLinkURLLength}
		}
	}
	return nil
}

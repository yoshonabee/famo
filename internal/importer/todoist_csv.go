package importer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"famo/internal/tasks"
)

// TodoistCSV reads a project exported from Todoist as CSV ("Export as CSV").
//
// Columns are matched by header name, so their order does not matter and
// unknown columns are ignored. Rows have a TYPE of task, section or note
// (meta rows are ignored). A note belongs to the task row above it, and a
// section applies to the tasks after it. INDENT gives subtask depth.
type TodoistCSV struct {
	FileName string
	Data     []byte
}

func (c TodoistCSV) Name() string { return c.FileName }

var (
	markdownLink = regexp.MustCompile(`\[([^\[\]]*)\]\((https?://[^\s)]+)\)`)
	labels       = map[string]map[string]string{
		"en": {
			"notes": "Notes", "section": "Section", "parent": "Subtask of", "priority": "Priority",
			"date": "Todoist date", "repeats": "Repeats", "time": "Time", "deadline": "Deadline",
			"duration": "Duration", "minutes": "min", "title": "Full title",
		},
		"zh-TW": {
			"notes": "備註", "section": "區段", "parent": "上層任務", "priority": "優先順序",
			"date": "Todoist 日期", "repeats": "重複", "time": "時間", "deadline": "期限",
			"duration": "預估時間", "minutes": "分鐘", "title": "完整標題",
		},
	}
)

func (c TodoistCSV) Read(ctx context.Context, opts Options) ([]Batch, error) {
	if len(c.Data) > MaxFileBytes {
		return nil, &SourceError{Code: "file_too_large", Detail: strconv.Itoa(MaxFileBytes >> 20)}
	}
	data := bytes.TrimPrefix(c.Data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return nil, &SourceError{Code: "not_utf8"}
	}
	project := cleanProjectName(strings.TrimSuffix(path.Base(strings.ReplaceAll(c.FileName, `\`, "/")), path.Ext(c.FileName)))
	if project == "" {
		project = "Todoist"
	}
	label := labels[opts.Locale]

	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	batch := Batch{Project: project, Tasks: []tasks.ImportItem{}}
	warn := func(row int, code, detail string) {
		batch.Warnings = append(batch.Warnings, Warning{File: c.FileName, Row: row, Code: code, Detail: clip(detail, 80)})
	}

	var columns map[string]int
	var section string
	var stack []string
	type draft struct {
		item     tasks.ImportItem
		notes    []string
		meta     []string
		links    []string
		original string // full title when it was shortened
	}
	var drafts []*draft
	var last *draft
	ordinals := map[string]int{}
	malformed := 0

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		row, _ := r.FieldPos(0)
		if err != nil {
			var parseErr *csv.ParseError
			if !errors.As(err, &parseErr) {
				return nil, err
			}
			batch.Stats.Rows++
			malformed++
			if malformed > 50 {
				return nil, &SourceError{Code: "too_many_malformed"}
			}
			warn(parseErr.Line, "malformed_row", "")
			continue
		}
		batch.Stats.Rows++
		if batch.Stats.Rows > MaxRows {
			return nil, &SourceError{Code: "too_many_rows", Detail: strconv.Itoa(MaxRows)}
		}
		if columns == nil {
			columns = map[string]int{}
			for i, name := range rec {
				columns[strings.ToUpper(strings.TrimSpace(name))] = i
			}
			_, hasType := columns["TYPE"]
			_, hasContent := columns["CONTENT"]
			if !hasType || !hasContent {
				return nil, &SourceError{Code: "not_todoist_csv"}
			}
			continue
		}
		get := func(name string) string {
			i, ok := columns[name]
			if !ok || i >= len(rec) {
				return ""
			}
			return strings.TrimSpace(rec[i])
		}
		kind := strings.ToLower(get("TYPE"))
		content := get("CONTENT")
		if kind == "" && content == "" && strings.TrimSpace(strings.Join(rec, "")) == "" {
			continue // blank separator row
		}
		switch kind {
		case "meta":
		case "section":
			batch.Stats.Sections++
			section = oneLine(content)
			stack, last = nil, nil
		case "note":
			if last == nil || content == "" {
				if content != "" {
					warn(row, "orphan_note", content)
				}
				continue
			}
			batch.Stats.Notes++
			last.notes = append(last.notes, content)
		case "task":
			title := oneLine(content)
			var links []string
			title = markdownLink.ReplaceAllStringFunc(title, func(m string) string {
				p := markdownLink.FindStringSubmatch(m)
				links = append(links, p[2])
				if p[1] == "" {
					return p[2]
				}
				return p[1]
			})
			title = strings.TrimSpace(title)
			if title == "" {
				warn(row, "empty_title", "")
				last = nil
				continue
			}
			indent := 1
			if v := get("INDENT"); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					warn(row, "bad_indent", v)
				} else {
					indent = n
				}
			}
			if indent-1 < len(stack) {
				stack = stack[:indent-1]
			}
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
				batch.Stats.Subtasks++
			}
			stack = append(stack, title)

			base := strings.Join([]string{strings.ToLower(project), section, parent, content}, "\x00")
			sum := sha256.Sum256([]byte(base))
			key := fmt.Sprintf("todoist-csv:%s:%d", hex.EncodeToString(sum[:16]), ordinals[base])
			ordinals[base]++

			d := &draft{item: tasks.ImportItem{Key: key}, links: links}
			if opts.Sections == SectionsPrefix && section != "" {
				title = "[" + section + "] " + title
			}
			if utf8.RuneCountInString(title) > tasks.MaxTitleRunes {
				d.original = title
				title = strings.TrimSpace(string([]rune(title)[:tasks.MaxTitleRunes-1])) + "…"
				warn(row, "title_truncated", title)
			}
			d.item.Title = title
			meta := func(k, v string) { d.meta = append(d.meta, "- "+label[k]+": "+v) }
			if opts.Sections == SectionsDescription && section != "" {
				meta("section", section)
			}
			if parent != "" {
				meta("parent", parent)
			}
			if p := get("PRIORITY"); p != "" {
				switch p {
				case "1", "2", "3":
					meta("priority", "p"+p)
				case "4":
				default:
					warn(row, "bad_priority", p)
				}
			}
			if raw := get("DATE"); raw != "" {
				parsed, ok := parseDate(raw)
				switch {
				case ok:
					d.item.ScheduledDate = parsed.Date
					if parsed.Time != "" {
						v := parsed.Time
						if tz := get("TIMEZONE"); tz != "" {
							v += " (" + tz + ")"
						}
						meta("time", v)
					}
				case parsed.Recurring:
					batch.Stats.RecurringDates++
					meta("repeats", raw)
				default:
					meta("date", raw)
					warn(row, "date_text", raw)
				}
			}
			if v := get("DEADLINE"); v != "" {
				meta("deadline", v)
			}
			if v := get("DURATION"); v != "" && !strings.EqualFold(get("DURATION_UNIT"), "none") {
				unit := get("DURATION_UNIT")
				if unit == "" || strings.EqualFold(unit, "minute") {
					unit = label["minutes"]
				}
				meta("duration", v+" "+unit)
			}
			d.item.Description = get("DESCRIPTION")
			drafts = append(drafts, d)
			last = d
			batch.Stats.Tasks++
		default:
			warn(row, "unknown_type", kind)
		}
	}
	if columns == nil {
		return nil, &SourceError{Code: "not_todoist_csv"}
	}

	for _, d := range drafts {
		var parts []string
		if d.original != "" {
			parts = append(parts, label["title"]+": "+d.original)
		}
		if d.item.Description != "" {
			parts = append(parts, d.item.Description)
		}
		if len(d.notes) > 0 {
			var b strings.Builder
			b.WriteString(label["notes"] + ":")
			for _, n := range d.notes {
				b.WriteString("\n- " + strings.ReplaceAll(strings.TrimSpace(n), "\n", "\n  "))
			}
			parts = append(parts, b.String())
		}
		if len(d.meta) > 0 {
			parts = append(parts, strings.Join(d.meta, "\n"))
		}
		desc := strings.Join(parts, "\n\n")
		if utf8.RuneCountInString(desc) > tasks.MaxDescriptionRunes {
			desc = string([]rune(desc)[:tasks.MaxDescriptionRunes-1]) + "…"
			batch.Warnings = append(batch.Warnings, Warning{File: c.FileName, Code: "description_truncated", Detail: clip(d.item.Title, 80)})
		}
		d.item.Description = desc

		urls := d.links
		for _, m := range markdownLink.FindAllStringSubmatch(desc, -1) {
			urls = append(urls, m[2])
		}
		seen := map[string]bool{}
		for _, raw := range urls {
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" || seen[raw] {
				continue
			}
			if utf8.RuneCountInString(raw) > tasks.MaxLinkURLRunes {
				batch.Warnings = append(batch.Warnings, Warning{File: c.FileName, Code: "link_too_long", Detail: clip(d.item.Title, 80)})
				continue
			}
			seen[raw] = true
			if len(d.item.Links) == tasks.MaxLinksPerTask {
				batch.Warnings = append(batch.Warnings, Warning{File: c.FileName, Code: "links_truncated", Detail: clip(d.item.Title, 80)})
				break
			}
			d.item.Links = append(d.item.Links, tasks.Link{URL: raw})
		}
		batch.Tasks = append(batch.Tasks, d.item)
	}
	return []Batch{batch}, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

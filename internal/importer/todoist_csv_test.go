package importer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"famo/internal/tasks"
)

func fixture(t *testing.T, name string) TodoistCSV {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return TodoistCSV{FileName: name, Data: data}
}

func readOne(t *testing.T, src TodoistCSV, opts Options) Batch {
	t.Helper()
	opts, err := opts.normalized()
	if err != nil {
		t.Fatal(err)
	}
	batches, err := src.Read(context.Background(), opts)
	if err != nil || len(batches) != 1 {
		t.Fatalf("read: %v %d", err, len(batches))
	}
	return batches[0]
}

func byTitle(t *testing.T, b Batch, title string) tasks.ImportItem {
	t.Helper()
	for _, item := range b.Tasks {
		if item.Title == title {
			return item
		}
	}
	t.Fatalf("no task %q in %+v", title, b.Tasks)
	return tasks.ImportItem{}
}

func contains(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

func TestTodoistCSVMapsTasksSectionsNotesAndSubtasks(t *testing.T) {
	b := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{Locale: "en"})
	if b.Project != "Home 家庭整修" {
		t.Fatalf("project %q", b.Project)
	}
	if b.Stats.Tasks != 8 || b.Stats.Sections != 2 || b.Stats.Notes != 2 || b.Stats.Subtasks != 2 || b.Stats.RecurringDates != 1 {
		t.Fatalf("stats %+v", b.Stats)
	}
	budget := byTitle(t, b, "Plan the kitchen budget")
	if budget.ScheduledDate != "2026-12-24" {
		t.Fatalf("date %q", budget.ScheduledDate)
	}
	contains(t, budget.Description,
		"Compare three quotes.\nKeep the total under the agreed limit.",
		"Notes:\n- Quote A is the cheapest, but has no warranty.\n- Ask about [warranty terms](https://example.com/warranty)",
		"- Priority: p1")
	if len(budget.Links) != 1 || budget.Links[0].URL != "https://example.com/warranty" {
		t.Fatalf("links %+v", budget.Links)
	}
	if strings.Contains(budget.Description, "Section:") {
		t.Fatal("task before any section has no section line")
	}

	sub := byTitle(t, b, "Collect quotes")
	if sub.ScheduledDate != "2026-12-20" {
		t.Fatalf("date %q", sub.ScheduledDate)
	}
	contains(t, sub.Description, "- Subtask of: Plan the kitchen budget", "- Priority: p2", "- Time: 14:30 (Asia/Taipei)", "- Duration: 45 min")
	deep := byTitle(t, b, "Email the contractor")
	contains(t, deep.Description, "- Subtask of: Collect quotes")
	if strings.Contains(deep.Description, "Priority") {
		t.Fatal("priority 4 is Todoist's default and is omitted")
	}

	guide := byTitle(t, b, "Read the permit guide")
	if guide.ScheduledDate != "2026-12-30" || len(guide.Links) != 1 || guide.Links[0].URL != "https://example.com/permits" {
		t.Fatalf("guide %+v", guide)
	}
	contains(t, guide.Description, "- Deadline: 2027-01-15", "- Priority: p3")
	if strings.Contains(guide.Description, "Subtask") {
		t.Fatal("indent resets to a top-level task")
	}

	paint := byTitle(t, b, "買油漆 (white paint)")
	if paint.ScheduledDate != "2026-12-28" {
		t.Fatalf("unicode task %+v", paint)
	}
	contains(t, paint.Description, "需要 5 公升", "- Section: Shopping 採購")

	water := byTitle(t, b, "Water the plants")
	if water.ScheduledDate != "" {
		t.Fatalf("recurring date must not schedule: %+v", water)
	}
	contains(t, water.Description, "- Repeats: every other day at 8am")
	if len(b.Tasks) != 8 {
		t.Fatalf("tasks %d", len(b.Tasks))
	}
	plumber := byTitle(t, b, "Call the plumber")
	contains(t, plumber.Description, "- Section: Later", "- Todoist date: next Friday")
	if plumber.ScheduledDate != "" {
		t.Fatal("natural-language date is text")
	}
	if strings.Contains(plumber.Description, "Alex") {
		t.Fatal("assignees are not copied")
	}
	warned := false
	for _, w := range b.Warnings {
		warned = warned || (w.Code == "date_text" && w.Detail == "next Friday")
	}
	if !warned {
		t.Fatalf("expected date_text warning: %+v", b.Warnings)
	}
}

func TestTodoistCSVLocalizesLabelsAndSectionModes(t *testing.T) {
	zh := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{})
	contains(t, byTitle(t, zh, "Collect quotes").Description, "- 上層任務: Plan the kitchen budget", "- 優先順序: p2", "- 預估時間: 45 分鐘")

	prefix := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{Sections: SectionsPrefix, Locale: "en"})
	paint := byTitle(t, prefix, "[Shopping 採購] 買油漆 (white paint)")
	if strings.Contains(paint.Description, "Section") {
		t.Fatalf("prefix mode keeps the section out of the description: %q", paint.Description)
	}
	skip := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{Sections: SectionsSkip, Locale: "en"})
	if strings.Contains(byTitle(t, skip, "買油漆 (white paint)").Description, "Shopping") {
		t.Fatal("skip mode drops the section")
	}
	// Keys do not depend on the section mode, so re-importing with another mode stays idempotent.
	if prefix.Tasks[0].Key != skip.Tasks[0].Key || prefix.Tasks[7].Key != skip.Tasks[7].Key {
		t.Fatal("keys changed with section mode")
	}
}

func TestTodoistCSVDates(t *testing.T) {
	b := readOne(t, fixture(t, "recurring.csv"), Options{Locale: "en"})
	if b.Stats.RecurringDates != 3 || len(b.Warnings) != 0 {
		t.Fatalf("stats %+v warnings %+v", b.Stats, b.Warnings)
	}
	for title, text := range map[string]string{"Pay rent": "every month", "Review weekly goals": "every Friday at 17:00", "每週整理信箱": "每週一"} {
		item := byTitle(t, b, title)
		if item.ScheduledDate != "" {
			t.Errorf("%s scheduled %q", title, item.ScheduledDate)
		}
		contains(t, item.Description, "- Repeats: "+text)
	}
	if got := byTitle(t, b, "Renew passport"); got.ScheduledDate != "2027-01-05" {
		t.Fatalf("passport %+v", got)
	}
	dentist := byTitle(t, b, "Dentist")
	if dentist.ScheduledDate != "2027-02-03" {
		t.Fatalf("dentist %+v", dentist)
	}
	contains(t, dentist.Description, "- Time: 09:15 (Europe/Berlin)", "- Duration: 30 min")
}

func TestParseDateFormats(t *testing.T) {
	for raw, want := range map[string]string{
		"2026-02-28": "2026-02-28", "2026-2-8": "2026-02-08", "2026/12/01": "2026-12-01",
		"Mar 3 2026": "2026-03-03", "March 3, 2026": "2026-03-03", "3 Mar 2026": "2026-03-03",
		"2026-03-03 9:00": "", "Mar 3 2026 3:30pm": "", "2026-03-03T23:59:59Z": "",
	} {
		got, ok := parseDate(raw)
		if !ok {
			t.Errorf("%q not parsed", raw)
			continue
		}
		if want != "" && got.Date != want {
			t.Errorf("%q = %q, want %q", raw, got.Date, want)
		}
	}
	for _, raw := range []string{"2026-02-30", "2026-13-01", "tomorrow", "Dec 25", "next week", "0000-00-00", ""} {
		if _, ok := parseDate(raw); ok {
			t.Errorf("%q should stay text", raw)
		}
	}
	if d, _ := parseDate("Mar 3 2026 3:30pm"); d.Time != "15:30" {
		t.Errorf("12 hour time: %+v", d)
	}
}

func TestTodoistCSVMalformedRows(t *testing.T) {
	b := readOne(t, fixture(t, "malformed.csv"), Options{Locale: "en"})
	titles := []string{}
	for _, item := range b.Tasks {
		titles = append(titles, item.Title)
	}
	if strings.Join(titles, "|") != "Good row|After the bad row|Bad indent|Short row" {
		t.Fatalf("titles %v", titles)
	}
	codes := map[string]int{}
	for _, w := range b.Warnings {
		codes[w.Code]++
		if w.File != "malformed.csv" {
			t.Fatalf("warning without file: %+v", w)
		}
	}
	for code, n := range map[string]int{"malformed_row": 1, "orphan_note": 1, "unknown_type": 1, "empty_title": 1, "bad_indent": 1, "bad_priority": 1} {
		if codes[code] != n {
			t.Errorf("%s warnings = %d, want %d (%+v)", code, codes[code], n, b.Warnings)
		}
	}
	contains(t, byTitle(t, b, "After the bad row").Description, "Notes:\n- Note on the task above")
	for _, w := range b.Warnings {
		if w.Code == "malformed_row" && w.Row != 3 {
			t.Errorf("malformed row line %d", w.Row)
		}
	}
}

func TestTodoistCSVRejectsUnusableFiles(t *testing.T) {
	cases := map[string]struct {
		data string
		code string
	}{
		"empty":       {"", "not_todoist_csv"},
		"wrong":       {"name,email\nA,a@example.com\n", "not_todoist_csv"},
		"latin1":      {"TYPE,CONTENT\ntask,caf\xe9\n", "not_utf8"},
		"too large":   {"TYPE,CONTENT\n" + strings.Repeat("task,x\n", MaxFileBytes/7+10), "file_too_large"},
		"too many":    {"TYPE,CONTENT\n" + strings.Repeat("task,x\n", MaxRows+1), "too_many_rows"},
		"all garbage": {"TYPE,CONTENT\n" + strings.Repeat("task,a\"b\n", 60), "too_many_malformed"},
	}
	for name, c := range cases {
		_, err := TodoistCSV{FileName: name + ".csv", Data: []byte(c.data)}.Read(context.Background(), Options{Locale: "en"})
		var srcErr *SourceError
		if !errors.As(err, &srcErr) || srcErr.Code != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
}

func TestTodoistCSVHandlesBOMColumnOrderAndLimits(t *testing.T) {
	long := strings.Repeat("長", tasks.MaxTitleRunes+50)
	data := "\xef\xbb\xbfCONTENT,priority,Type\n" + long + ",2,task\n"
	b := readOne(t, TodoistCSV{FileName: `C:\exports\Work stuff.CSV`, Data: []byte(data)}, Options{Locale: "en"})
	if b.Project != "Work stuff" || len(b.Tasks) != 1 {
		t.Fatalf("%+v", b)
	}
	item := b.Tasks[0]
	if n := len([]rune(item.Title)); n != tasks.MaxTitleRunes || !strings.HasSuffix(item.Title, "…") {
		t.Fatalf("title length %d", n)
	}
	contains(t, item.Description, "Full title: "+long, "- Priority: p2")
	if len(b.Warnings) != 1 || b.Warnings[0].Code != "title_truncated" {
		t.Fatalf("warnings %+v", b.Warnings)
	}

	big := "TYPE,CONTENT,DESCRIPTION\ntask,Big," + strings.Repeat("字", tasks.MaxDescriptionRunes+5) + "\n"
	b = readOne(t, TodoistCSV{FileName: "big.csv", Data: []byte(big)}, Options{Locale: "en"})
	if n := len([]rune(b.Tasks[0].Description)); n != tasks.MaxDescriptionRunes {
		t.Fatalf("description length %d", n)
	}
	if len(b.Warnings) != 1 || b.Warnings[0].Code != "description_truncated" {
		t.Fatalf("warnings %+v", b.Warnings)
	}

	longLink := "TYPE,CONTENT,DESCRIPTION\ntask,Long link,\"[x](https://example.com/" + strings.Repeat("a", tasks.MaxLinkURLRunes) + ")\"\n"
	b = readOne(t, TodoistCSV{FileName: "long-link.csv", Data: []byte(longLink)}, Options{Locale: "en"})
	if len(b.Tasks[0].Links) != 0 || len(b.Warnings) != 1 || b.Warnings[0].Code != "link_too_long" {
		t.Fatalf("long link %+v %+v", b.Tasks[0].Links, b.Warnings)
	}

	var many strings.Builder
	many.WriteString("TYPE,CONTENT,DESCRIPTION\ntask,Links,\"")
	for i := 0; i < tasks.MaxLinksPerTask+3; i++ {
		many.WriteString("[l](https://example.com/" + strconv.Itoa(i) + ") ")
	}
	many.WriteString("[dup](https://example.com/0)\"\n")
	b = readOne(t, TodoistCSV{FileName: "links.csv", Data: []byte(many.String())}, Options{Locale: "en"})
	if len(b.Tasks[0].Links) != tasks.MaxLinksPerTask || len(b.Warnings) != 1 || b.Warnings[0].Code != "links_truncated" {
		t.Fatalf("links %d warnings %+v", len(b.Tasks[0].Links), b.Warnings)
	}
}

func TestTodoistCSVLinksInTitle(t *testing.T) {
	data := "TYPE,CONTENT\ntask,Compare [A](https://example.com/a) with [](https://example.com/b) and [bad](javascript:alert(1))\n"
	b := readOne(t, TodoistCSV{FileName: "x.csv", Data: []byte(data)}, Options{Locale: "en"})
	item := b.Tasks[0]
	if item.Title != "Compare A with https://example.com/b and [bad](javascript:alert(1))" {
		t.Fatalf("title %q", item.Title)
	}
	if len(item.Links) != 2 || item.Links[0].URL != "https://example.com/a" || item.Links[1].URL != "https://example.com/b" {
		t.Fatalf("links %+v", item.Links)
	}
}

func TestIdenticalRowsGetDistinctStableKeys(t *testing.T) {
	a := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{Locale: "en"})
	b := readOne(t, fixture(t, "Home 家庭整修.csv"), Options{Locale: "en"})
	seen := map[string]bool{}
	for i, item := range a.Tasks {
		if item.Key != b.Tasks[i].Key || seen[item.Key] {
			t.Fatalf("key %q not stable or unique", item.Key)
		}
		seen[item.Key] = true
	}
}

package tasks

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"famo/internal/agent"
)

type exportedData struct {
	Format     string          `json:"format"`
	Version    int             `json:"version"`
	AppVersion string          `json:"app_version"`
	ExportedAt string          `json:"exported_at"`
	Includes   exportIncludes  `json:"includes"`
	Settings   ExportSettings  `json:"settings"`
	Projects   []ExportProject `json:"projects"`
	Boards     []ExportBoard   `json:"boards"`
	Tasks      []Task          `json:"tasks"`
}

func exportToStruct(t *testing.T, s *Store, opts ExportOptions) exportedData {
	t.Helper()
	var buf bytes.Buffer
	if err := s.ExportJSON(t.Context(), &buf, opts); err != nil {
		t.Fatal(err)
	}
	var data exportedData
	if err := json.Unmarshal(buf.Bytes(), &data); err != nil {
		t.Fatalf("export is not valid JSON: %v\n%s", err, buf.String())
	}
	return data
}

// seedExportData builds a store with Projects, Boards, links, dates, a
// completed task and a deleted task.
func seedExportData(t *testing.T, s *Store) (deleted Task) {
	t.Helper()
	ctx := t.Context()
	work, err := s.CreateProject(ctx, ProjectInput{Name: "工作 Work", Color: ptr("#4f87cc"), WorkspacePrompt: ptr("Use \"strict\" mode")})
	if err != nil {
		t.Fatal(err)
	}
	home, err := s.CreateProject(ctx, ProjectInput{Name: "Home"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBoard(ctx, BoardInput{Name: "Everything", Icon: ptr("star"), ProjectIDs: []string{work.ID, home.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBoard(ctx, BoardInput{Name: "Empty"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.Create(ctx, CreateInput{Title: "Write report", ScheduledDate: "2026-12-01", ProjectID: work.ID,
		Description: "line1\nline2 \"quoted\", with comma", Links: []Link{{URL: "https://example.com/a?b=1&c=2"}, {URL: "https://example.org"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Act(ctx, a.ID, Action{Op: "complete_task", Version: a.Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, CreateInput{Title: "Undated, unassigned"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, CreateInput{Title: "表情 😀 task", ProjectID: home.ID, ScheduledDate: "2026-12-05"}); err != nil {
		t.Fatal(err)
	}
	doomed, err := s.Create(ctx, CreateInput{Title: "Delete me", ProjectID: home.ID})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err = s.Act(ctx, doomed.ID, Action{Op: "delete_item", Version: doomed.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveWorkspace(ctx, agentWorkspace(t.TempDir(), "Prompt 提示")); err != nil {
		t.Fatal(err)
	}
	return deleted
}

func agentWorkspace(dir, prompt string) agent.Workspace {
	return agent.Workspace{Dir: dir, Prompt: prompt}
}

func TestExportJSONCompleteAndRoundTrip(t *testing.T) {
	src := openTest(t)
	deleted := seedExportData(t, src)

	data := exportToStruct(t, src, ExportOptions{AppVersion: "1.2.3", Now: time.Date(2026, 12, 5, 1, 2, 3, 0, time.UTC)})
	if data.Format != "famo-export" || data.Version != 1 || data.AppVersion != "1.2.3" || data.ExportedAt != "2026-12-05T01:02:03Z" || data.Includes.Deleted {
		t.Fatalf("header: %+v", data)
	}
	if len(data.Projects) != 2 || len(data.Boards) != 2 || len(data.Tasks) != 3 {
		t.Fatalf("counts: %d projects, %d boards, %d tasks", len(data.Projects), len(data.Boards), len(data.Tasks))
	}
	for _, task := range data.Tasks {
		if task.ID == deleted.ID {
			t.Fatal("deleted task exported without include_deleted")
		}
	}

	dst := openTest(t)
	sum, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{Settings: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Projects.Created != 2 || sum.Boards.Created != 2 || sum.Tasks.Created != 3 || !sum.SettingsApplied {
		t.Fatalf("summary: %+v", sum)
	}
	assertSameData(t, src, dst, ExportOptions{})
}

func exportReader(t *testing.T, s *Store, opts ExportOptions) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	if err := s.ExportJSON(t.Context(), &buf, opts); err != nil {
		t.Fatal(err)
	}
	return &buf
}

// assertSameData compares two stores through their exports. Versions are a
// local concurrency counter and restart at 1 on import, so they are ignored,
// as are the export header fields.
func assertSameData(t *testing.T, want, got *Store, opts ExportOptions) {
	t.Helper()
	a, b := exportToStruct(t, want, opts), exportToStruct(t, got, opts)
	for _, d := range []*exportedData{&a, &b} {
		d.ExportedAt = ""
		for i := range d.Projects {
			d.Projects[i].Version = 0
		}
		for i := range d.Boards {
			d.Boards[i].Version = 0
		}
		for i := range d.Tasks {
			d.Tasks[i].Version = 0
		}
	}
	wantJSON, _ := json.MarshalIndent(a, "", " ")
	gotJSON, _ := json.MarshalIndent(b, "", " ")
	if !bytes.Equal(wantJSON, gotJSON) {
		t.Fatalf("data differs\nwant: %s\n got: %s", wantJSON, gotJSON)
	}
}

func TestExportIncludeDeletedHonorsRetention(t *testing.T) {
	s := openTest(t)
	recent := softDeleteAt(t, s, time.Now().Add(-time.Hour))
	expired := softDeleteAt(t, s, time.Now().Add(-8*24*time.Hour))
	active := createTest(t, s)

	ids := func(opts ExportOptions) []string {
		var out []string
		for _, task := range exportToStruct(t, s, opts).Tasks {
			out = append(out, task.ID)
		}
		return out
	}
	if got := ids(ExportOptions{}); len(got) != 1 || got[0] != active.ID {
		t.Fatalf("default export: %v", got)
	}
	got := ids(ExportOptions{IncludeDeleted: true})
	if len(got) != 2 || !contains(got, active.ID) || !contains(got, recent.ID) || contains(got, expired.ID) {
		t.Fatalf("include deleted: %v", got)
	}
	if !exportToStruct(t, s, ExportOptions{IncludeDeleted: true}).Includes.Deleted {
		t.Fatal("includes.deleted not recorded")
	}

	dst := openTest(t)
	if _, err := dst.ImportExport(t.Context(), exportReader(t, s, ExportOptions{IncludeDeleted: true}), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	assertSameData(t, s, dst, ExportOptions{IncludeDeleted: true})
	list, err := dst.ListRecentlyDeleted(t.Context())
	if err != nil || len(list) != 1 || list[0].ID != recent.ID {
		t.Fatalf("imported Recently Deleted: %v, %v", list, err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestExportOmitsSecretsAndSyncState(t *testing.T) {
	s := openTest(t)
	seedExportData(t, s)
	if _, err := s.db.Exec(`INSERT INTO sync_binding(id,url,account) VALUES(1,'https://sync.example.test','secret-account')`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.ExportJSON(t.Context(), &buf, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"sync.example.test", "secret-account", "api_enabled", "token", "outbox"} {
		if strings.Contains(buf.String(), leak) {
			t.Errorf("export contains %q", leak)
		}
	}
}

func readCSV(t *testing.T, raw []byte) [][]string {
	t.Helper()
	if !bytes.HasPrefix(raw, []byte("\xEF\xBB\xBF")) {
		t.Fatal("CSV does not start with a UTF-8 byte order mark")
	}
	records, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	if err != nil {
		t.Fatalf("CSV does not parse: %v", err)
	}
	return records
}

func TestExportCSVContentAndEscaping(t *testing.T) {
	s := openTest(t)
	seedExportData(t, s)
	hostile, err := s.Create(t.Context(), CreateInput{Title: "=HYPERLINK(\"http://evil\",\"x\")", Description: "@SUM(A1)\n+1\n-2\n\tTAB", ProjectID: ""})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.ExportCSV(t.Context(), &buf, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	records := readCSV(t, buf.Bytes())
	if strings.Join(records[0], ",") != "id,title,notes,date,project,completed_at,created_at,updated_at,links,deleted_at" {
		t.Fatalf("header: %v", records[0])
	}
	if len(records) != 5 {
		t.Fatalf("rows: %d", len(records)-1)
	}
	by := map[string][]string{}
	for _, r := range records[1:] {
		by[r[0]] = r
	}
	h := by[hostile.ID]
	if h[1] != "'=HYPERLINK(\"http://evil\",\"x\")" || h[2] != "'@SUM(A1)\n+1\n-2\n\tTAB" {
		t.Fatalf("formula not neutralized: %q", h)
	}
	var report, emoji []string
	for _, r := range records[1:] {
		switch r[1] {
		case "Write report":
			report = r
		case "表情 😀 task":
			emoji = r
		}
	}
	if report[2] != "line1\nline2 \"quoted\", with comma" || report[3] != "2026-12-01" || report[4] != "工作 Work" ||
		report[8] != "https://example.com/a?b=1&c=2\nhttps://example.org" || report[5] == "" || report[6] == "" || report[7] == "" || report[9] != "" {
		t.Fatalf("report row: %q", report)
	}
	if emoji[4] != "Home" || emoji[3] != "2026-12-05" {
		t.Fatalf("unicode row: %q", emoji)
	}
}

func TestNeutralizeFormula(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "plain": "plain", "=1+1": "'=1+1", "+1": "'+1", "-1": "'-1", "@a": "'@a",
		"\tx": "'\tx", "\rx": "'\rx", "a=b": "a=b", "工作": "工作", " =1": " =1",
	} {
		if got := neutralizeFormula(in); got != want {
			t.Errorf("neutralizeFormula(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExportCSVIncludesDeletedColumn(t *testing.T) {
	s := openTest(t)
	deleted := softDeleteAt(t, s, time.Now().Add(-time.Hour))
	var buf bytes.Buffer
	if err := s.ExportCSV(t.Context(), &buf, ExportOptions{IncludeDeleted: true}); err != nil {
		t.Fatal(err)
	}
	records := readCSV(t, buf.Bytes())
	if len(records) != 2 || records[1][0] != deleted.ID || records[1][9] == "" {
		t.Fatalf("records: %q", records)
	}
}

// pageRecorder fails the test if the export buffers everything before writing.
type pageRecorder struct {
	buf    bytes.Buffer
	writes int
	onGrow func(total int)
}

func (p *pageRecorder) Write(b []byte) (int, error) {
	p.writes++
	p.buf.Write(b)
	if p.onGrow != nil {
		p.onGrow(p.buf.Len())
	}
	return len(b), nil
}

func bulkInsert(t *testing.T, s *Store, n int) {
	t.Helper()
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		task := Task{ID: fmt.Sprintf("bulk%08d", i), Title: fmt.Sprintf("Task %d", i), Description: strings.Repeat("note ", 20),
			CreatedAt: base, UpdatedAt: base, Version: 1, Links: []Link{}}
		raw, _ := json.Marshal(task)
		if _, err := tx.Exec(`INSERT INTO tasks(id,version,document) VALUES(?,?,?)`, task.ID, 1, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestExportStreamsLargeDatasetWithoutHoldingTheDatabase(t *testing.T) {
	s := openTest(t)
	const n = 25_000
	bulkInsert(t, s, n)
	for i, format := range []string{ExportJSON, ExportCSV} {
		t.Run(format, func(t *testing.T) {
			// Earlier subtests added one task each, and this one adds one more.
			want := n + i + 1
			rec := &pageRecorder{}
			wrote := false
			// A write from inside the export would block forever if a query
			// kept the store's only connection open between pages.
			rec.onGrow = func(total int) {
				if wrote || total < 200_000 {
					return
				}
				wrote = true
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := s.Create(ctx, CreateInput{Title: "written during " + format}); err != nil {
					t.Errorf("write during export: %v", err)
				}
			}
			if err := s.Export(t.Context(), rec, format, ExportOptions{}); err != nil {
				t.Fatal(err)
			}
			if !wrote {
				t.Fatal("export finished without producing output progressively")
			}
			if rec.writes < 50 {
				t.Fatalf("only %d writes for %d bytes: output is not streamed", rec.writes, rec.buf.Len())
			}
			var rows int
			if format == ExportJSON {
				var data exportedData
				if err := json.Unmarshal(rec.buf.Bytes(), &data); err != nil {
					t.Fatal(err)
				}
				rows = len(data.Tasks)
			} else {
				rows = len(readCSV(t, rec.buf.Bytes())) - 1
			}
			if rows != want {
				t.Fatalf("exported %d tasks, want %d", rows, want)
			}
		})
	}
}

func TestExportRejectsUnknownFormat(t *testing.T) {
	if err := openTest(t).Export(t.Context(), io.Discard, "xml", ExportOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestExportFileIsAtomic(t *testing.T) {
	s := openTest(t)
	createTest(t, s)
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	if err := os.WriteFile(path, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.ExportFile(cancelled, path, ExportJSON, ExportOptions{}); err == nil {
		t.Fatal("expected the cancelled export to fail")
	}
	if got, _ := os.ReadFile(path); string(got) != "previous" {
		t.Fatalf("failed export replaced the destination: %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
	if err := s.ExportFile(t.Context(), path, ExportJSON, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	var data exportedData
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &data); err != nil || len(data.Tasks) != 1 {
		t.Fatalf("export file: %v %s", err, raw)
	}
}

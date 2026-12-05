package tasks

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Export file identity. The JSON schema is documented in docs/data-export.md.
const (
	ExportFormatName    = "famo-export"
	ExportFormatVersion = 1
	exportPageSize      = 500
)

const (
	ExportJSON = "json"
	ExportCSV  = "csv"
)

// ExportOptions select what an export contains.
type ExportOptions struct {
	// IncludeDeleted adds tasks in Recently Deleted (deleted within the
	// retention period and still restorable). Permanently expired tasks are
	// never exported.
	IncludeDeleted bool
	// AppVersion is recorded in the JSON header.
	AppVersion string
	// Now overrides the export time in tests.
	Now time.Time
}

// ExportProject is a Project in a JSON export. id, name, color and position
// match the sync collection document; workspace fields and version are local.
type ExportProject struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Color           string `json:"color"`
	Position        int    `json:"position"`
	WorkspaceDir    string `json:"workspace_dir"`
	WorkspacePrompt string `json:"workspace_prompt"`
	Version         int    `json:"version"`
}

// ExportBoard is a Board in a JSON export.
type ExportBoard struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Icon       string   `json:"icon"`
	ProjectIDs []string `json:"project_ids"`
	Version    int      `json:"version"`
}

// ExportSettings holds the settings that travel with a data export. Secrets,
// tokens, sync destinations and the Agent API switch are never exported.
type ExportSettings struct {
	AgentWorkspace struct {
		Dir    string `json:"dir"`
		Prompt string `json:"prompt"`
	} `json:"agent_workspace"`
}

type exportIncludes struct {
	Deleted bool `json:"deleted"`
}

// ExportCSVColumns is the CSV header, in order.
var ExportCSVColumns = []string{"id", "title", "notes", "date", "project", "completed_at", "created_at", "updated_at", "links", "deleted_at"}

// Export writes the data in the requested format ("json" or "csv").
func (s *Store) Export(ctx context.Context, w io.Writer, format string, opts ExportOptions) error {
	switch format {
	case ExportJSON:
		return s.ExportJSON(ctx, w, opts)
	case ExportCSV:
		return s.ExportCSV(ctx, w, opts)
	}
	return fmt.Errorf("%w：匯出格式須為 json 或 csv", ErrInvalid)
}

// ExportJSON streams a complete, re-importable export. Tasks are read in
// pages so the single database connection is released between pages and the
// memory use does not grow with the number of tasks. The result is not a
// point-in-time snapshot if tasks change while it is written.
func (s *Store) ExportJSON(ctx context.Context, w io.Writer, opts ExportOptions) error {
	projects, err := s.ListProjects(ctx)
	if err != nil {
		return err
	}
	boards, err := s.ListBoards(ctx)
	if err != nil {
		return err
	}
	workspace, err := s.Workspace(ctx)
	if err != nil {
		return err
	}
	var settings ExportSettings
	settings.AgentWorkspace.Dir, settings.AgentWorkspace.Prompt = workspace.Dir, workspace.Prompt
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	version := opts.AppVersion
	if version == "" {
		version = "dev"
	}

	out := bufio.NewWriterSize(w, 64<<10)
	field := func(name string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%q:%s", name, raw)
		return err
	}
	if _, err := out.WriteString("{"); err != nil {
		return err
	}
	header := []struct {
		name  string
		value any
	}{
		{"format", ExportFormatName},
		{"version", ExportFormatVersion},
		{"app_version", version},
		{"exported_at", now.UTC().Format(time.RFC3339Nano)},
		{"includes", exportIncludes{Deleted: opts.IncludeDeleted}},
		{"settings", settings},
	}
	for _, h := range header {
		if err := field(h.name, h.value); err != nil {
			return err
		}
		if _, err := out.WriteString(",\n"); err != nil {
			return err
		}
	}
	exportProjects := make([]ExportProject, len(projects))
	for i, p := range projects {
		exportProjects[i] = ExportProject{p.ID, p.Name, p.Color, i, p.WorkspaceDir, p.WorkspacePrompt, p.Version}
	}
	if err := field("projects", exportProjects); err != nil {
		return err
	}
	if _, err := out.WriteString(",\n"); err != nil {
		return err
	}
	if boards == nil {
		boards = []Board{}
	}
	exportBoards := make([]ExportBoard, len(boards))
	for i, b := range boards {
		if b.ProjectIDs == nil {
			b.ProjectIDs = []string{}
		}
		exportBoards[i] = ExportBoard{b.ID, b.Name, b.Icon, b.ProjectIDs, b.Version}
	}
	if err := field("boards", exportBoards); err != nil {
		return err
	}
	if _, err := out.WriteString(",\n\"tasks\":["); err != nil {
		return err
	}
	first := true
	err = s.forEachExportTask(ctx, opts.IncludeDeleted, func(t Task) error {
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		sep := ",\n"
		if first {
			sep, first = "\n", false
		}
		if _, err := out.WriteString(sep); err != nil {
			return err
		}
		_, err = out.Write(raw)
		return err
	})
	if err != nil {
		return err
	}
	if _, err := out.WriteString("\n]}\n"); err != nil {
		return err
	}
	return out.Flush()
}

// ExportCSV streams tasks as UTF-8 CSV with a byte order mark so that Excel
// detects the encoding. Cells that a spreadsheet could read as a formula are
// prefixed with an apostrophe.
func (s *Store) ExportCSV(ctx context.Context, w io.Writer, opts ExportOptions) error {
	projects, err := s.ListProjects(ctx)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	if _, err := io.WriteString(w, "\xEF\xBB\xBF"); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write(ExportCSVColumns); err != nil {
		return err
	}
	stamp := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	count := 0
	err = s.forEachExportTask(ctx, opts.IncludeDeleted, func(t Task) error {
		links := make([]string, len(t.Links))
		for i, l := range t.Links {
			links[i] = l.URL
		}
		record := []string{
			t.ID, t.Title, t.Description, t.ScheduledDate, names[t.ProjectID],
			stamp(t.CompletedAt), t.CreatedAt.UTC().Format(time.RFC3339), t.UpdatedAt.UTC().Format(time.RFC3339),
			strings.Join(links, "\n"), stamp(t.DeletedAt),
		}
		for i, cell := range record {
			record[i] = neutralizeFormula(cell)
		}
		if err := cw.Write(record); err != nil {
			return err
		}
		if count++; count%exportPageSize == 0 {
			cw.Flush()
			return cw.Error()
		}
		return nil
	})
	if err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

// neutralizeFormula stops spreadsheets from evaluating user text as a formula
// (CSV injection). Cells beginning with = + - @ tab or carriage return get a
// leading apostrophe, which spreadsheets hide and treat as a text marker.
func neutralizeFormula(cell string) string {
	if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
		return "'" + cell
	}
	return cell
}

// forEachExportTask visits tasks in manual order, one page per query.
func (s *Store) forEachExportTask(ctx context.Context, includeDeleted bool, visit func(Task) error) error {
	cutoff := time.Now().UTC().Add(-deletionRetention)
	seen := map[string]struct{}{}
	position := int64(-1) << 62
	for {
		rows, err := s.db.QueryContext(ctx, `
			SELECT o.position,t.document FROM tasks t JOIN task_order o ON o.task_id=t.id
			WHERE o.position>@after AND (t.deleted_at IS NULL OR (@deleted AND unixepoch(json_extract(t.document,'$.deleted_at'))>=@cutoff))
			ORDER BY o.position LIMIT @limit`,
			sql.Named("after", position), sql.Named("deleted", includeDeleted), sql.Named("cutoff", cutoff.Unix()), sql.Named("limit", exportPageSize))
		if err != nil {
			return err
		}
		n := 0
		var page []Task
		for rows.Next() {
			var raw string
			var t Task
			if err := rows.Scan(&position, &raw); err != nil {
				rows.Close()
				return err
			}
			n++
			if err := json.Unmarshal([]byte(raw), &t); err != nil {
				rows.Close()
				return fmt.Errorf("讀取任務：%w", err)
			}
			page = append(page, t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, t := range page {
			if t.DeletedAt != nil && !canRestore(t, cutoff) {
				continue
			}
			if _, dup := seen[t.ID]; dup {
				continue
			}
			seen[t.ID] = struct{}{}
			if t.Links == nil {
				t.Links = []Link{}
			}
			if err := visit(t); err != nil {
				return err
			}
		}
		if n < exportPageSize {
			return nil
		}
	}
}

// ExportFile writes an export to path. The destination is replaced only after
// the whole export succeeded, so a failure never leaves a partial file.
func (s *Store) ExportFile(ctx context.Context, path, format string, opts ExportOptions) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".famo-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = s.Export(ctx, file, format, opts)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(file.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// ExportFilename is the suggested download name, for example famo-export-2026-12-05.json.
func ExportFilename(format string, now time.Time) string {
	return "famo-export-" + now.Format(time.DateOnly) + "." + format
}

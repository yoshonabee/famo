package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxExportImportBytes bounds the size of a JSON export that is read into memory.
const MaxExportImportBytes = 256 << 20

// Import modes.
const (
	// ImportMerge keeps what already exists: a Project, Board or task whose ID
	// is already present is left unchanged and counted as skipped.
	ImportMerge = "merge"
	// ImportAsNew gives every task, Project and Board a new ID, so importing
	// the same file twice duplicates its tasks.
	ImportAsNew = "new"
)

// ImportOptions control ImportExport.
type ImportOptions struct {
	Mode string // ImportMerge (default) or ImportAsNew
	// Settings also restores the Agent workspace settings from the file.
	Settings bool
	// DryRun reports what would change and rolls everything back.
	DryRun bool
}

// ImportCounts counts the items of one kind.
type ImportCounts struct {
	Created int `json:"created"`
	// Matched items already exist locally (same ID, or the same name for
	// Projects and Boards) and were left unchanged.
	Matched int `json:"matched"`
}

// ImportSummary reports what ImportExport did.
type ImportSummary struct {
	DryRun   bool         `json:"dry_run"`
	Projects ImportCounts `json:"projects"`
	Boards   ImportCounts `json:"boards"`
	Tasks    ImportCounts `json:"tasks"`
	// SettingsApplied is true when the Agent workspace settings were restored.
	SettingsApplied bool `json:"settings_applied"`
}

type exportFile struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Settings *ExportSettings `json:"settings"`
	Projects []ExportProject `json:"projects"`
	Boards   []ExportBoard   `json:"boards"`
	Tasks    []Task          `json:"tasks"`
}

// ImportExport reads a famo-export JSON file and adds its contents in a single
// transaction: on any error nothing is written.
//
// Imported tasks keep their ID (merge mode), text, dates, links, completed and
// deleted state, and manual order. Their version restarts at 1, as for any
// task created in this database, because versions are a local concurrency
// counter and a synced database expects new tasks to begin at version 1.
//
// TODO: expose this as a Source of the importer package once the Todoist
// importer lands, so the UI can offer one import flow with a preview.
func (s *Store) ImportExport(ctx context.Context, r io.Reader, opts ImportOptions) (ImportSummary, error) {
	switch opts.Mode {
	case "":
		opts.Mode = ImportMerge
	case ImportMerge, ImportAsNew:
	default:
		return ImportSummary{}, fmt.Errorf("%w：匯入模式須為 merge 或 new", ErrInvalid)
	}
	file, err := readExportFile(r)
	if err != nil {
		return ImportSummary{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportSummary{}, err
	}
	defer tx.Rollback()
	summary := ImportSummary{DryRun: opts.DryRun}
	asNew := opts.Mode == ImportAsNew

	// Projects keep the file's order and are appended after existing ones.
	slices.SortStableFunc(file.Projects, func(a, b ExportProject) int { return a.Position - b.Position })
	projectIDs := make(map[string]string, len(file.Projects))
	for _, p := range file.Projects {
		target, created, err := importProject(ctx, tx, p, asNew)
		if err != nil {
			return ImportSummary{}, err
		}
		projectIDs[p.ID] = target
		if created {
			summary.Projects.Created++
		} else {
			summary.Projects.Matched++
		}
	}
	for _, b := range file.Boards {
		created, err := importBoard(ctx, tx, b, projectIDs, asNew)
		if err != nil {
			return ImportSummary{}, err
		}
		if created {
			summary.Boards.Created++
		} else {
			summary.Boards.Matched++
		}
	}
	now := time.Now().UTC()
	for _, t := range file.Tasks {
		created, err := importTask(ctx, tx, t, projectIDs, asNew, now)
		if err != nil {
			return ImportSummary{}, err
		}
		if created {
			summary.Tasks.Created++
		} else {
			summary.Tasks.Matched++
		}
	}
	if opts.Settings && file.Settings != nil {
		applied, err := importSettings(ctx, tx, *file.Settings)
		if err != nil {
			return ImportSummary{}, err
		}
		summary.SettingsApplied = applied
	}
	if opts.DryRun {
		return summary, nil
	}
	return summary, tx.Commit()
}

func readExportFile(r io.Reader) (exportFile, error) {
	var file exportFile
	dec := json.NewDecoder(io.LimitReader(r, MaxExportImportBytes+1))
	if err := dec.Decode(&file); err != nil {
		return file, fmt.Errorf("%w：無法讀取匯出檔：%v", ErrInvalid, err)
	}
	if dec.InputOffset() > MaxExportImportBytes {
		return file, fmt.Errorf("%w：匯出檔超過 %d MB", ErrInvalid, MaxExportImportBytes>>20)
	}
	if file.Format != ExportFormatName {
		return file, fmt.Errorf("%w：這不是 Famo 匯出檔（format 須為 %s）", ErrInvalid, ExportFormatName)
	}
	if file.Version != ExportFormatVersion {
		return file, fmt.Errorf("%w：不支援的匯出檔版本 %d，此版本只能匯入第 %d 版", ErrInvalid, file.Version, ExportFormatVersion)
	}
	seen := map[string]bool{}
	for _, p := range file.Projects {
		if p.ID == "" || seen["p"+p.ID] {
			return file, fmt.Errorf("%w：Project ID 不可空白或重複", ErrInvalid)
		}
		seen["p"+p.ID] = true
	}
	for _, b := range file.Boards {
		if b.ID == "" || seen["b"+b.ID] {
			return file, fmt.Errorf("%w：Board ID 不可空白或重複", ErrInvalid)
		}
		seen["b"+b.ID] = true
	}
	for i, t := range file.Tasks {
		if t.ID == "" || seen["t"+t.ID] {
			return file, fmt.Errorf("%w：第 %d 件任務的 ID 空白或重複", ErrInvalid, i+1)
		}
		seen["t"+t.ID] = true
	}
	return file, nil
}

func importProject(ctx context.Context, tx *sql.Tx, p ExportProject, asNew bool) (pid string, created bool, err error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\x00\r\n") {
		return "", false, fmt.Errorf("%w：Project 名稱須為 1 到 80 個字元，且不可換行", ErrInvalid)
	}
	if !asNew {
		err = tx.QueryRowContext(ctx, `SELECT id FROM projects WHERE id=?`, p.ID).Scan(&pid)
		if err == nil {
			return pid, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	// Names are unique, so a Project with the same name is the same Project.
	err = tx.QueryRowContext(ctx, `SELECT id FROM projects WHERE name=?`, name).Scan(&pid)
	if err == nil {
		return pid, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	pid = p.ID
	if asNew {
		pid = id()
	}
	color := strings.ToUpper(strings.TrimSpace(p.Color))
	if !projectColorPattern.MatchString(color) {
		color = defaultProjectColor
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO projects(id,name,color,workspace_dir,workspace_prompt,version,position)
		SELECT ?,?,?,?,?,1,COALESCE(MAX(position),-1)+1 FROM projects`,
		pid, name, color, p.WorkspaceDir, p.WorkspacePrompt)
	if err != nil {
		return "", false, projectWriteError(err)
	}
	return pid, true, nil
}

func importBoard(ctx context.Context, tx *sql.Tx, b ExportBoard, projectIDs map[string]string, asNew bool) (created bool, err error) {
	in, err := validateBoardInput(BoardInput{Name: b.Name, ProjectIDs: nil})
	if err != nil {
		return false, err
	}
	var existing string
	if !asNew {
		err = tx.QueryRowContext(ctx, `SELECT id FROM boards WHERE id=?`, b.ID).Scan(&existing)
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM boards WHERE name=?`, in.Name).Scan(&existing)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	icon := b.Icon
	if !slices.Contains(boardIcons, icon) {
		icon = defaultBoardIcon
	}
	boardID := b.ID
	if asNew {
		boardID = id()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO boards(id,name,icon,version) VALUES(?,?,?,1)`, boardID, in.Name, icon); err != nil {
		return false, err
	}
	linked := map[string]bool{}
	for _, fileProjectID := range b.ProjectIDs {
		target, ok := projectIDs[fileProjectID]
		if !ok {
			return false, fmt.Errorf("%w：Board「%s」引用了檔案中不存在的 Project", ErrInvalid, in.Name)
		}
		if linked[target] {
			continue
		}
		linked[target] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_projects(board_id,project_id) VALUES(?,?)`, boardID, target); err != nil {
			return false, err
		}
	}
	return true, nil
}

func importTask(ctx context.Context, tx *sql.Tx, t Task, projectIDs map[string]string, asNew bool, now time.Time) (created bool, err error) {
	if !asNew {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=?)`, t.ID).Scan(&exists); err != nil {
			return false, err
		}
		if exists {
			return false, nil
		}
	} else {
		t.ID = id()
	}
	t.Title = strings.TrimSpace(t.Title)
	if t.ProjectID != "" {
		target, ok := projectIDs[t.ProjectID]
		if !ok {
			return false, fmt.Errorf("%w：任務「%s」引用了檔案中不存在的 Project", ErrInvalid, t.Title)
		}
		t.ProjectID = target
	}
	if t.Links == nil {
		t.Links = []Link{}
	}
	for i := range t.Links {
		t.Links[i].URL = strings.TrimSpace(t.Links[i].URL)
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = t.CreatedAt
	}
	t.Version = 1
	if err := validate(t); err != nil {
		return false, fmt.Errorf("%w：任務「%s」：%v", ErrInvalid, t.Title, err)
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,completed_at,deleted_at,version,document) VALUES(?,?,?,?,?)`,
		t.ID, t.CompletedAt, t.DeletedAt, t.Version, string(raw))
	return err == nil, err
}

func importSettings(ctx context.Context, tx *sql.Tx, settings ExportSettings) (bool, error) {
	workspace := settings.AgentWorkspace
	prompt, err := normalizeWorkspacePrompt(workspace.Prompt)
	if err != nil {
		return false, err
	}
	// The folder belongs to the machine that exported it. Keep the local one
	// when the path does not exist here.
	dir, err := normalizeWorkspaceDir(workspace.Dir)
	if err != nil {
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT workspace_dir FROM agent_preferences WHERE id=1`).Scan(&current); err != nil {
			return false, err
		}
		dir = current
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_preferences SET workspace_dir=?,workspace_prompt=? WHERE id=1`, dir, prompt)
	return err == nil, err
}

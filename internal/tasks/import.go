package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"
)

// Field limits that importers must respect. They match the shared sync field
// limits (title 500, description 50,000, 100 links, URL 4,096, Project name
// 80), counted in Unicode code points.
//
// TODO: replace these with the shared limit constants once the sync limits
// change (PR #61) is merged.
const (
	MaxTitleRunes       = 500
	MaxDescriptionRunes = 50000
	MaxProjectNameRunes = 80
	MaxLinksPerTask     = 100
	MaxLinkURLRunes     = 4096
)

// importSchema records which external item produced which task so a repeated
// import can skip items that were already imported. It is local to this
// database and is not synchronized.
const importSchema = `
CREATE TABLE IF NOT EXISTS task_imports (
    import_key TEXT PRIMARY KEY,
    task_id TEXT NOT NULL
);
`

// ImportItem is one task an importer wants to create.
type ImportItem struct {
	// Key identifies the item in its source. Items whose key was imported
	// before, and whose task still exists, are skipped.
	Key           string
	Title         string
	Description   string
	ScheduledDate string
	Links         []Link
}

// ImportGroup is a set of items for one Project. A group without ProjectID
// uses the Project named ProjectName, creating it when missing.
type ImportGroup struct {
	ProjectID   string
	ProjectName string
	Items       []ImportItem
}

type ImportGroupResult struct {
	ProjectID      string `json:"project_id"`
	ProjectName    string `json:"project_name"`
	ProjectCreated bool   `json:"project_created"`
	Created        int    `json:"created"`
	Skipped        int    `json:"skipped"`
	// Duplicate is aligned with the group's items.
	Duplicate []bool `json:"-"`
}

// ImportTasks creates every group in one transaction: any failure leaves the
// database unchanged. With dryRun it reports what would happen and rolls back.
func (s *Store) ImportTasks(ctx context.Context, groups []ImportGroup, dryRun bool) ([]ImportGroupResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	seen := map[string]bool{}
	results := make([]ImportGroupResult, 0, len(groups))
	for _, group := range groups {
		result := ImportGroupResult{Duplicate: make([]bool, len(group.Items))}
		if group.ProjectID != "" {
			if err := validateProject(ctx, tx, group.ProjectID); err != nil {
				return nil, err
			}
			result.ProjectID = group.ProjectID
			err = tx.QueryRowContext(ctx, `SELECT name FROM projects WHERE id=?`, group.ProjectID).Scan(&result.ProjectName)
			if err != nil {
				return nil, err
			}
		} else {
			name, err := importProjectName(group.ProjectName)
			if err != nil {
				return nil, err
			}
			err = tx.QueryRowContext(ctx, `SELECT id,name FROM projects WHERE name=?`, name).Scan(&result.ProjectID, &result.ProjectName)
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				result.ProjectID, result.ProjectName, result.ProjectCreated = id(), name, true
				color := projectColors[rand.IntN(len(projectColors))]
				if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id,name,color,workspace_dir,workspace_prompt,version,position)
					SELECT ?,?,?,'','',1,COALESCE(MAX(position),-1)+1 FROM projects`, result.ProjectID, result.ProjectName, color); err != nil {
					return nil, projectWriteError(err)
				}
			}
		}
		for i, item := range group.Items {
			if item.Key == "" {
				return nil, fmt.Errorf("%w：匯入項目缺少識別碼", ErrInvalid)
			}
			var imported bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
				SELECT 1 FROM task_imports i JOIN tasks t ON t.id=i.task_id WHERE i.import_key=?)`, item.Key).Scan(&imported); err != nil {
				return nil, err
			}
			if imported || seen[item.Key] {
				result.Duplicate[i] = true
				result.Skipped++
				continue
			}
			seen[item.Key] = true
			task, err := newTask(CreateInput{
				Title: item.Title, ScheduledDate: item.ScheduledDate, ProjectID: result.ProjectID,
				Description: item.Description, Links: item.Links,
			}, now)
			if err != nil {
				return nil, fmt.Errorf("%w：%v", ErrInvalid, err)
			}
			if utf8.RuneCountInString(task.Title) > MaxTitleRunes || utf8.RuneCountInString(task.Description) > MaxDescriptionRunes ||
				len(task.Links) > MaxLinksPerTask || strings.ContainsAny(task.Title, "\r\n") || tooLongLink(task.Links) {
				return nil, fmt.Errorf("%w：任務內容超過長度限制", ErrInvalid)
			}
			raw, err := json.Marshal(task)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,version,document) VALUES(?,?,?)`, task.ID, task.Version, string(raw)); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO task_imports(import_key,task_id) VALUES(?,?)`, item.Key, task.ID); err != nil {
				return nil, err
			}
			result.Created++
		}
		results = append(results, result)
	}
	if dryRun {
		return results, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

func importProjectName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxProjectNameRunes || strings.ContainsAny(name, "\x00\r\n") {
		return "", fmt.Errorf("%w：Project 名稱須為 1 到 80 個字元，且不可換行", ErrInvalid)
	}
	return name, nil
}

func tooLongLink(links []Link) bool {
	for _, l := range links {
		if utf8.RuneCountInString(l.URL) > MaxLinkURLRunes {
			return true
		}
	}
	return false
}

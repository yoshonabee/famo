// Package importer moves tasks from other task managers into Famo.
//
// A Source reads one kind of input (today a Todoist CSV export) and returns
// batches of tasks already mapped to Famo's model. Plan previews or commits
// those batches and knows nothing about the input format, so a source that
// calls a remote API can be added without changing it.
package importer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"famo/internal/tasks"
)

const (
	MaxFiles      = 10
	MaxFileBytes  = 1 << 20
	MaxRows       = 5000
	MaxTotalTasks = 10000
	SampleSize    = 20
	maxWarnings   = 100
)

// Section placement modes.
const (
	SectionsDescription = "description"
	SectionsPrefix      = "prefix"
	SectionsSkip        = "skip"
)

// Options control how a source maps foreign data.
type Options struct {
	Sections string // SectionsDescription (default), SectionsPrefix or SectionsSkip
	Locale   string // "en" or "zh-TW" (default); language of generated description labels
}

func (o Options) normalized() (Options, error) {
	switch o.Sections {
	case "":
		o.Sections = SectionsDescription
	case SectionsDescription, SectionsPrefix, SectionsSkip:
	default:
		return o, fmt.Errorf("%w：不支援的區段處理方式", tasks.ErrInvalid)
	}
	if o.Locale != "en" {
		o.Locale = "zh-TW"
	}
	return o, nil
}

// Warning describes input that was skipped or changed. The UI localizes Code;
// Detail carries untranslated values such as a title or date.
type Warning struct {
	File   string `json:"file"`
	Row    int    `json:"row,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Stats counts what a source found.
type Stats struct {
	Rows           int `json:"rows"`
	Tasks          int `json:"tasks"`
	Sections       int `json:"sections"`
	Notes          int `json:"notes"`
	Subtasks       int `json:"subtasks"`
	RecurringDates int `json:"recurring_dates"`
}

// Batch is the tasks of one source project.
type Batch struct {
	Project  string // the project's name in the source
	Tasks    []tasks.ImportItem
	Stats    Stats
	Warnings []Warning
}

// SourceError is a problem that makes a whole source unusable.
type SourceError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

func (e *SourceError) Error() string { return e.Code + ": " + e.Detail }

// Source reads tasks from one input.
type Source interface {
	// Name is shown to the user, for example a file name.
	Name() string
	Read(ctx context.Context, opts Options) ([]Batch, error)
}

// Target decides which Famo Project receives the tasks.
type Target struct {
	// Mode is "file" (one Project per source project, created when missing),
	// "existing" (ProjectID), or "new" (Name, reused if it already exists).
	Mode      string `json:"mode"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
}

type SourceReport struct {
	Name     string       `json:"name"`
	Project  string       `json:"project"`
	Stats    Stats        `json:"stats"`
	Warnings int          `json:"warnings"`
	Error    *SourceError `json:"error,omitempty"`
}

type ProjectReport struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created bool   `json:"created"`
	Tasks   int    `json:"tasks"`
}

type PreviewTask struct {
	Source        string   `json:"source"`
	Project       string   `json:"project"`
	Title         string   `json:"title"`
	ScheduledDate string   `json:"scheduled_date"`
	Description   string   `json:"description"`
	Links         []string `json:"links"`
	Duplicate     bool     `json:"duplicate"`
}

// Report is the result of a preview or a commit.
type Report struct {
	Committed    bool            `json:"committed"`
	Sources      []SourceReport  `json:"sources"`
	Projects     []ProjectReport `json:"projects"`
	Total        int             `json:"total"`
	New          int             `json:"new"`
	Duplicates   int             `json:"duplicates"`
	Sample       []PreviewTask   `json:"sample"`
	Warnings     []Warning       `json:"warnings"`
	WarningCount int             `json:"warning_count"`
}

// Plan reads every source and previews the import, or with commit creates all
// tasks in one transaction. Nothing is written if any source fails or any
// task is rejected.
func Plan(ctx context.Context, store *tasks.Store, sources []Source, target Target, opts Options, commit bool) (Report, error) {
	opts, err := opts.normalized()
	if err != nil {
		return Report{}, err
	}
	if len(sources) == 0 || len(sources) > MaxFiles {
		return Report{}, fmt.Errorf("%w：請選擇 1 到 %d 個檔案", tasks.ErrInvalid, MaxFiles)
	}
	switch target.Mode {
	case "file":
	case "existing":
		if target.ProjectID == "" {
			return Report{}, fmt.Errorf("%w：找不到指定的 Project", tasks.ErrInvalid)
		}
	case "new":
		target.Name = cleanProjectName(target.Name)
		if target.Name == "" {
			return Report{}, fmt.Errorf("%w：Project 名稱須為 1 到 80 個字元，且不可換行", tasks.ErrInvalid)
		}
	default:
		return Report{}, fmt.Errorf("%w：請選擇匯入的目標 Project", tasks.ErrInvalid)
	}

	report := Report{Sources: []SourceReport{}, Projects: []ProjectReport{}, Sample: []PreviewTask{}, Warnings: []Warning{}}
	type origin struct{ source, project string }
	var groups []tasks.ImportGroup
	var origins [][]origin // per group, aligned with its items
	failed := false
	total := 0
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		batches, err := source.Read(ctx, opts)
		sr := SourceReport{Name: source.Name()}
		var srcErr *SourceError
		if errors.As(err, &srcErr) {
			sr.Error = srcErr
			failed = true
			report.Sources = append(report.Sources, sr)
			continue
		}
		if err != nil {
			return Report{}, err
		}
		for _, b := range batches {
			total += len(b.Tasks)
			if total > MaxTotalTasks {
				return Report{}, fmt.Errorf("%w：一次最多匯入 %d 件任務", tasks.ErrInvalid, MaxTotalTasks)
			}
			sr.Project = b.Project
			sr.Stats.add(b.Stats)
			sr.Warnings += len(b.Warnings)
			report.WarningCount += len(b.Warnings)
			for _, w := range b.Warnings {
				if len(report.Warnings) < maxWarnings {
					report.Warnings = append(report.Warnings, w)
				}
			}
			var group *tasks.ImportGroup
			var marks *[]origin
			switch target.Mode {
			case "file":
				groups = append(groups, tasks.ImportGroup{ProjectName: b.Project})
				origins = append(origins, nil)
			default:
				if len(groups) == 0 {
					groups = append(groups, tasks.ImportGroup{ProjectID: target.ProjectID, ProjectName: target.Name})
					origins = append(origins, nil)
				}
			}
			group, marks = &groups[len(groups)-1], &origins[len(origins)-1]
			for _, item := range b.Tasks {
				group.Items = append(group.Items, item)
				*marks = append(*marks, origin{source.Name(), b.Project})
			}
		}
		report.Sources = append(report.Sources, sr)
	}
	if failed {
		if commit {
			return Report{}, fmt.Errorf("%w：有檔案無法匯入", tasks.ErrInvalid)
		}
		return report, nil
	}

	results, err := store.ImportTasks(ctx, groups, !commit)
	if err != nil {
		return Report{}, err
	}
	report.Committed = commit
	for i, res := range results {
		report.Total += res.Created + res.Skipped
		report.New += res.Created
		report.Duplicates += res.Skipped
		report.Projects = append(report.Projects, ProjectReport{ID: res.ProjectID, Name: res.ProjectName, Created: res.ProjectCreated, Tasks: res.Created})
		for j, item := range groups[i].Items {
			if len(report.Sample) >= SampleSize {
				break
			}
			links := make([]string, len(item.Links))
			for k, l := range item.Links {
				links[k] = l.URL
			}
			report.Sample = append(report.Sample, PreviewTask{
				Source: origins[i][j].source, Project: res.ProjectName, Title: item.Title,
				ScheduledDate: item.ScheduledDate, Description: item.Description, Links: links, Duplicate: res.Duplicate[j],
			})
		}
	}
	return report, nil
}

func (s *Stats) add(o Stats) {
	s.Rows += o.Rows
	s.Tasks += o.Tasks
	s.Sections += o.Sections
	s.Notes += o.Notes
	s.Subtasks += o.Subtasks
	s.RecurringDates += o.RecurringDates
}

// cleanProjectName makes a name valid for a Project: one line, trimmed, at most 80 characters.
func cleanProjectName(name string) string {
	name = strings.Join(strings.Fields(strings.ReplaceAll(name, "\x00", "")), " ")
	if utf8.RuneCountInString(name) > tasks.MaxProjectNameRunes {
		name = strings.TrimSpace(string([]rune(name)[:tasks.MaxProjectNameRunes]))
	}
	return name
}

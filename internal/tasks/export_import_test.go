package tasks

import (
	"errors"
	"strings"
	"testing"
)

func importString(t *testing.T, s *Store, doc string, opts ImportOptions) (ImportSummary, error) {
	t.Helper()
	return s.ImportExport(t.Context(), strings.NewReader(doc), opts)
}

func TestImportMergeSkipsExistingIDsAndIsIdempotent(t *testing.T) {
	src := openTest(t)
	seedExportData(t, src)
	dst := openTest(t)
	first, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{})
	if err != nil || first.Tasks.Created != 3 {
		t.Fatalf("first import: %+v, %v", first, err)
	}
	// A local edit must survive a second import of the same file.
	list, _ := dst.List(t.Context())
	edited := list[0]
	if _, err := dst.Act(t.Context(), edited.ID, Action{Op: "rename", Title: ptr("Edited locally"), Version: edited.Version}); err != nil {
		t.Fatal(err)
	}
	second, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Tasks.Created != 0 || second.Tasks.Matched != 3 || second.Projects.Created != 0 || second.Boards.Created != 0 {
		t.Fatalf("second import: %+v", second)
	}
	got, err := dst.Get(t.Context(), edited.ID)
	if err != nil || got.Title != "Edited locally" {
		t.Fatalf("local edit lost: %+v, %v", got, err)
	}
	after, _ := dst.List(t.Context())
	if len(after) != 3 {
		t.Fatalf("duplicates after second import: %d", len(after))
	}
}

func TestImportMergeIntoPopulatedStoreMapsProjectsByName(t *testing.T) {
	src := openTest(t)
	seedExportData(t, src)
	dst := openTest(t)
	existing, err := dst.CreateProject(t.Context(), ProjectInput{Name: "home"}) // same name, different case and ID
	if err != nil {
		t.Fatal(err)
	}
	local := createTest(t, dst)
	sum, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Projects.Created != 1 || sum.Projects.Matched != 1 || sum.Tasks.Created != 3 {
		t.Fatalf("summary: %+v", sum)
	}
	projects, _ := dst.ListProjects(t.Context())
	if len(projects) != 2 {
		t.Fatalf("projects: %+v", projects)
	}
	other := projects[0].ID
	if other == existing.ID {
		other = projects[1].ID
	}
	tasks, _ := dst.List(t.Context())
	var assigned int
	for _, task := range tasks {
		if task.ProjectID == existing.ID {
			assigned++
		}
	}
	if assigned != 1 || tasks[0].ID != local.ID {
		t.Fatalf("task for Home not mapped to the existing Project, local task not kept first: %+v", tasks)
	}
	boards, _ := dst.ListBoards(t.Context())
	for _, b := range boards {
		for _, id := range b.ProjectIDs {
			if id != existing.ID && id != other {
				t.Fatalf("board references unknown project %s", id)
			}
		}
	}
}

func TestImportAsNewDuplicatesWithFreshIDs(t *testing.T) {
	src := openTest(t)
	seedExportData(t, src)
	dst := openTest(t)
	for i := 0; i < 2; i++ {
		sum, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{Mode: ImportAsNew})
		if err != nil || sum.Tasks.Created != 3 {
			t.Fatalf("import %d: %+v, %v", i, sum, err)
		}
	}
	list, _ := dst.List(t.Context())
	if len(list) != 6 {
		t.Fatalf("tasks = %d, want 6", len(list))
	}
	orig, _ := src.List(t.Context())
	for _, task := range list {
		for _, o := range orig {
			if task.ID == o.ID {
				t.Fatalf("as-new import kept ID %s", o.ID)
			}
		}
	}
	// Projects and Boards have unique names, so the second import reuses them.
	if p, _ := dst.ListProjects(t.Context()); len(p) != 2 {
		t.Fatalf("projects: %+v", p)
	}
	if b, _ := dst.ListBoards(t.Context()); len(b) != 2 {
		t.Fatalf("boards: %+v", b)
	}
}

func TestImportDryRunAndFailureLeaveDatabaseUnchanged(t *testing.T) {
	src := openTest(t)
	seedExportData(t, src)
	dst := openTest(t)
	sum, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{DryRun: true})
	if err != nil || !sum.DryRun || sum.Tasks.Created != 3 {
		t.Fatalf("dry run: %+v, %v", sum, err)
	}
	if list, _ := dst.List(t.Context()); len(list) != 0 {
		t.Fatal("dry run wrote tasks")
	}
	if p, _ := dst.ListProjects(t.Context()); len(p) != 0 {
		t.Fatal("dry run wrote projects")
	}
	// The second task is invalid, so the first must not be kept either.
	doc := `{"format":"famo-export","version":1,"projects":[{"id":"p","name":"P"}],"tasks":[
		{"id":"a","title":"ok"},{"id":"b","title":"bad date","scheduled_date":"2026-13-40"}]}`
	if _, err := importString(t, dst, doc, ImportOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if list, _ := dst.List(t.Context()); len(list) != 0 {
		t.Fatal("failed import was partly applied")
	}
	if p, _ := dst.ListProjects(t.Context()); len(p) != 0 {
		t.Fatal("failed import kept projects")
	}
}

func TestImportRejectsInvalidFiles(t *testing.T) {
	for name, doc := range map[string]string{
		"not json":        `hello`,
		"wrong format":    `{"format":"famo-theme","version":1}`,
		"future version":  `{"format":"famo-export","version":2}`,
		"no version":      `{"format":"famo-export"}`,
		"duplicate ids":   `{"format":"famo-export","version":1,"tasks":[{"id":"a","title":"x"},{"id":"a","title":"y"}]}`,
		"empty id":        `{"format":"famo-export","version":1,"tasks":[{"title":"x"}]}`,
		"empty title":     `{"format":"famo-export","version":1,"tasks":[{"id":"a","title":"  "}]}`,
		"bad link":        `{"format":"famo-export","version":1,"tasks":[{"id":"a","title":"x","links":[{"url":"javascript:alert(1)"}]}]}`,
		"unknown project": `{"format":"famo-export","version":1,"tasks":[{"id":"a","title":"x","project_id":"nope"}]}`,
		"bad project":     `{"format":"famo-export","version":1,"projects":[{"id":"p","name":"two\nlines"}]}`,
		"board project":   `{"format":"famo-export","version":1,"boards":[{"id":"b","name":"B","project_ids":["nope"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := importString(t, openTest(t), doc, ImportOptions{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if _, err := importString(t, openTest(t), `{"format":"famo-export","version":1}`, ImportOptions{Mode: "overwrite"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown mode: %v", err)
	}
}

func TestImportToleratesUnknownFieldsAndFixesVersions(t *testing.T) {
	dst := openTest(t)
	doc := `{"format":"famo-export","version":1,"future":{"x":1},"projects":[{"id":"p","name":"P","color":"nonsense","extra":1}],
		"boards":[{"id":"b","name":"B","icon":"unknown","project_ids":["p"]}],
		"tasks":[{"id":"a","title":" Hi ","version":9,"project_id":"p","created_at":"2026-01-02T03:04:05Z","updated_at":"2026-02-02T03:04:05Z","completed_at":"2026-02-02T03:04:05Z"}]}`
	if _, err := importString(t, dst, doc, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	task, err := dst.Get(t.Context(), "a")
	if err != nil || task.Title != "Hi" || task.Version != 1 || task.CompletedAt == nil || task.CreatedAt.Year() != 2026 || task.Links == nil {
		t.Fatalf("task: %+v, %v", task, err)
	}
	if p, _ := dst.ListProjects(t.Context()); p[0].Color != defaultProjectColor || p[0].Version != 1 {
		t.Fatalf("project: %+v", p)
	}
	if b, _ := dst.ListBoards(t.Context()); b[0].Icon != defaultBoardIcon || len(b[0].ProjectIDs) != 1 {
		t.Fatalf("board: %+v", b)
	}
}

// A synced database requires new tasks to begin at version 1.
func TestImportedTasksQueueForSyncAsNewTasks(t *testing.T) {
	src := openTest(t)
	task := createTest(t, src)
	for i := 0; i < 3; i++ {
		var err error
		task, err = src.Act(t.Context(), task.ID, Action{Op: "update", Description: ptr("rev"), Version: task.Version})
		if err != nil {
			t.Fatal(err)
		}
	}
	dst := openTest(t)
	if _, err := dst.db.Exec(`INSERT INTO sync_binding(id,url,account) VALUES(1,'https://sync.example.test','a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	var base, version int
	if err := dst.db.QueryRow(`SELECT base_version,json_extract(document,'$.version') FROM sync_outbox WHERE task_id=?`, task.ID).Scan(&base, &version); err != nil {
		t.Fatal(err)
	}
	if base != 0 || version != 1 {
		t.Fatalf("outbox base_version=%d version=%d, want 0 and 1", base, version)
	}
}

func TestImportSettingsOnlyWhenRequestedAndKeepsMissingFolder(t *testing.T) {
	src := openTest(t)
	seedExportData(t, src)
	dst := openTest(t)
	if _, err := dst.ImportExport(t.Context(), exportReader(t, src, ExportOptions{}), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if w, _ := dst.Workspace(t.Context()); w.Dir != "" || w.Prompt != "" {
		t.Fatalf("settings imported without being requested: %+v", w)
	}
	local := t.TempDir()
	if _, err := dst.SaveWorkspace(t.Context(), agentWorkspace(local, "")); err != nil {
		t.Fatal(err)
	}
	doc := `{"format":"famo-export","version":1,"settings":{"agent_workspace":{"dir":"/does/not/exist","prompt":"P"}}}`
	sum, err := importString(t, dst, doc, ImportOptions{Settings: true})
	if err != nil || !sum.SettingsApplied {
		t.Fatalf("%+v, %v", sum, err)
	}
	if w, _ := dst.Workspace(t.Context()); w.Dir != local || w.Prompt != "P" {
		t.Fatalf("workspace: %+v", w)
	}
}

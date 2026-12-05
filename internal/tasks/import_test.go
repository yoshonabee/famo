package tasks

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestImportTasksCreatesProjectAndSkipsImportedKeys(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	groups := []ImportGroup{{ProjectName: "  Inbox  ", Items: []ImportItem{
		{Key: "a", Title: "First", ScheduledDate: "2026-12-24", Description: "d", Links: []Link{{URL: "https://example.com"}}},
		{Key: "b", Title: "Second"},
		{Key: "a", Title: "Repeated key in one batch"},
	}}}
	preview, err := s.ImportTasks(ctx, groups, true)
	if err != nil || preview[0].Created != 2 || preview[0].Skipped != 1 || !preview[0].ProjectCreated {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if list, _ := s.List(ctx); len(list) != 0 {
		t.Fatal("preview must not write")
	}
	if projects, _ := s.ListProjects(ctx); len(projects) != 0 {
		t.Fatal("preview must not create a project")
	}

	res, err := s.ImportTasks(ctx, groups, false)
	if err != nil || res[0].Created != 2 || res[0].ProjectName != "Inbox" {
		t.Fatalf("import %+v %v", res, err)
	}
	list, _ := s.List(ctx)
	if len(list) != 2 || list[0].Title != "First" || list[1].Title != "Second" || list[0].ProjectID != res[0].ProjectID ||
		list[0].ScheduledDate != "2026-12-24" || len(list[0].Links) != 1 || list[0].Version != 1 {
		t.Fatalf("tasks %+v", list)
	}

	again, err := s.ImportTasks(ctx, []ImportGroup{{ProjectName: "inbox", Items: groups[0].Items[:2]}}, false)
	if err != nil || again[0].Created != 0 || again[0].Skipped != 2 || again[0].ProjectCreated || again[0].ProjectID != res[0].ProjectID {
		t.Fatalf("re-import %+v %v", again, err)
	}
	// A different target Project does not turn the same source task into a new one.
	other, err := s.CreateProject(ctx, ProjectInput{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := s.ImportTasks(ctx, []ImportGroup{{ProjectID: other.ID, Items: groups[0].Items[:1]}}, false)
	if err != nil || moved[0].Created != 0 {
		t.Fatalf("moved %+v %v", moved, err)
	}
	if list, _ = s.List(ctx); len(list) != 2 {
		t.Fatalf("duplicates created: %d", len(list))
	}

	// A deleted import stays deleted, but once its task row is gone the key can be imported again.
	if _, err := s.Act(ctx, list[1].ID, Action{Op: "delete_item", Version: list[1].Version}); err != nil {
		t.Fatal(err)
	}
	if res, _ = s.ImportTasks(ctx, groups[:1], false); res[0].Created != 0 {
		t.Fatalf("deleted task came back: %+v", res)
	}
	if _, err := s.db.Exec(`DELETE FROM task_order WHERE task_id=?; DELETE FROM tasks WHERE id=?`, list[1].ID, list[1].ID); err != nil {
		t.Fatal(err)
	}
	if res, _ = s.ImportTasks(ctx, groups[:1], false); res[0].Created != 1 {
		t.Fatalf("purged key not reusable: %+v", res)
	}
}

func TestImportTasksIsAtomic(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	good := ImportItem{Key: "k1", Title: "Fine"}
	cases := map[string][]ImportGroup{
		"missing project":  {{ProjectName: "New", Items: []ImportItem{good}}, {ProjectID: "nope", Items: []ImportItem{{Key: "k2", Title: "x"}}}},
		"blank title":      {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: " "}}}},
		"bad date":         {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: "x", ScheduledDate: "2026-02-30"}}}},
		"bad link":         {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: "x", Links: []Link{{URL: "javascript:1"}}}}}},
		"long title":       {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: strings.Repeat("a", MaxTitleRunes+1)}}}},
		"long description": {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: "x", Description: strings.Repeat("a", MaxDescriptionRunes+1)}}}},
		"missing key":      {{ProjectName: "New", Items: []ImportItem{good, {Title: "x"}}}},
		"bad project name": {{ProjectName: "two\nlines", Items: []ImportItem{good}}},
		"long link":        {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: "x", Links: []Link{{URL: "https://example.com/" + strings.Repeat("a", MaxLinkURLRunes)}}}}}},
		"too many links":   {{ProjectName: "New", Items: []ImportItem{good, {Key: "k2", Title: "x", Links: make([]Link, MaxLinksPerTask+1)}}}},
	}
	for name, groups := range cases {
		if _, err := s.ImportTasks(ctx, groups, false); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if list, _ := s.List(ctx); len(list) != 0 {
			t.Errorf("%s: tasks leaked: %d", name, len(list))
		}
		if projects, _ := s.ListProjects(ctx); len(projects) != 0 {
			t.Errorf("%s: project leaked", name)
		}
		var keys int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM task_imports`).Scan(&keys); err != nil || keys != 0 {
			t.Errorf("%s: import keys leaked: %d %v", name, keys, err)
		}
	}
}

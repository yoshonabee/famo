package importer

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"famo/internal/tasks"
)

func openStore(t *testing.T) *tasks.Store {
	t.Helper()
	s, err := tasks.Open(filepath.Join(t.TempDir(), "famo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sources(t *testing.T, names ...string) []Source {
	var out []Source
	for _, n := range names {
		out = append(out, fixture(t, n))
	}
	return out
}

func TestPlanPreviewThenCommitIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	opts := Options{Locale: "en"}
	files := sources(t, "Home 家庭整修.csv", "recurring.csv")

	preview, err := Plan(ctx, s, files, Target{Mode: "file"}, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Committed || preview.Total != 13 || preview.New != 13 || preview.Duplicates != 0 || len(preview.Projects) != 2 ||
		!preview.Projects[0].Created || preview.Projects[0].Name != "Home 家庭整修" || preview.Projects[1].Name != "recurring" {
		t.Fatalf("preview %+v", preview)
	}
	if len(preview.Sample) != 13 || preview.Sample[0].Title != "Plan the kitchen budget" || preview.Sample[0].Project != "Home 家庭整修" {
		t.Fatalf("sample %+v", preview.Sample)
	}
	if list, _ := s.List(ctx); len(list) != 0 {
		t.Fatal("preview wrote tasks")
	}
	if preview.WarningCount != 1 || len(preview.Warnings) != 1 {
		t.Fatalf("warnings %+v", preview.Warnings)
	}

	done, err := Plan(ctx, s, files, Target{Mode: "file"}, opts, true)
	if err != nil || !done.Committed || done.New != 13 {
		t.Fatalf("commit %+v %v", done, err)
	}
	list, _ := s.List(ctx)
	if len(list) != 13 {
		t.Fatalf("tasks %d", len(list))
	}

	again, err := Plan(ctx, s, files, Target{Mode: "file"}, opts, true)
	if err != nil || again.New != 0 || again.Duplicates != 13 || again.Projects[0].Created {
		t.Fatalf("re-import %+v %v", again, err)
	}
	if list, _ = s.List(ctx); len(list) != 13 {
		t.Fatalf("re-import duplicated tasks: %d", len(list))
	}
	preview, _ = Plan(ctx, s, files, Target{Mode: "file"}, opts, false)
	if !preview.Sample[0].Duplicate {
		t.Fatal("preview should flag already imported tasks")
	}
}

func TestPlanTargets(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	opts := Options{Locale: "en"}
	files := sources(t, "Home 家庭整修.csv", "recurring.csv")

	res, err := Plan(ctx, s, files, Target{Mode: "new", Name: "  Moved\nfrom Todoist "}, opts, true)
	if err != nil || len(res.Projects) != 1 || res.Projects[0].Name != "Moved from Todoist" || res.New != 13 {
		t.Fatalf("new %+v %v", res, err)
	}
	// Reusing the name adds to the same Project; the keys are per source file, so the same files are duplicates.
	res, err = Plan(ctx, s, files, Target{Mode: "new", Name: "moved from todoist"}, opts, true)
	if err != nil || res.Projects[0].Created || res.New != 0 {
		t.Fatalf("reuse %+v %v", res, err)
	}
	projects, _ := s.ListProjects(ctx)
	existing, err := Plan(ctx, s, sources(t, "malformed.csv"), Target{Mode: "existing", ProjectID: projects[0].ID}, opts, true)
	if err != nil || existing.New != 4 || existing.Projects[0].ID != projects[0].ID || existing.Projects[0].Created {
		t.Fatalf("existing %+v %v", existing, err)
	}
	for name, target := range map[string]Target{
		"missing id":   {Mode: "existing"},
		"unknown id":   {Mode: "existing", ProjectID: "nope"},
		"blank name":   {Mode: "new", Name: " \n "},
		"unknown mode": {Mode: "other"},
		"no mode":      {},
	} {
		if _, err := Plan(ctx, s, files, target, opts, true); !errors.Is(err, tasks.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Plan(ctx, s, files, Target{Mode: "file"}, Options{Sections: "bogus"}, false); !errors.Is(err, tasks.ErrInvalid) {
		t.Errorf("sections: %v", err)
	}
	if _, err := Plan(ctx, s, nil, Target{Mode: "file"}, opts, false); !errors.Is(err, tasks.ErrInvalid) {
		t.Errorf("no files: %v", err)
	}
	many := make([]Source, MaxFiles+1)
	for i := range many {
		many[i] = files[0]
	}
	if _, err := Plan(ctx, s, many, Target{Mode: "file"}, opts, false); !errors.Is(err, tasks.ErrInvalid) {
		t.Errorf("too many files: %v", err)
	}
}

func TestPlanReportsBadFilesAndNeverCommitsPartially(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	files := append(sources(t, "recurring.csv"), TodoistCSV{FileName: "notes.csv", Data: []byte("a,b\n1,2\n")})

	preview, err := Plan(ctx, s, files, Target{Mode: "file"}, Options{Locale: "en"}, false)
	if err != nil || len(preview.Sources) != 2 || preview.Sources[0].Error != nil || preview.Sources[1].Error == nil ||
		preview.Sources[1].Error.Code != "not_todoist_csv" {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if _, err := Plan(ctx, s, files, Target{Mode: "file"}, Options{Locale: "en"}, true); !errors.Is(err, tasks.ErrInvalid) {
		t.Fatalf("commit: %v", err)
	}
	if list, _ := s.List(ctx); len(list) != 0 {
		t.Fatal("partial import")
	}
	if projects, _ := s.ListProjects(ctx); len(projects) != 0 {
		t.Fatal("partial project")
	}
}

func TestPlanTotalTaskCap(t *testing.T) {
	var data []byte
	data = append(data, "TYPE,CONTENT\n"...)
	for i := 0; i < MaxRows*3/4; i++ {
		data = append(data, "task,x\n"...)
	}
	src := TodoistCSV{FileName: "big.csv", Data: data}
	many := []Source{src, src, src}
	_, err := Plan(context.Background(), openStore(t), many, Target{Mode: "file"}, Options{}, false)
	if !errors.Is(err, tasks.ErrInvalid) {
		t.Fatalf("%v", err)
	}
}

func TestPlanSampleIsCapped(t *testing.T) {
	var data []byte
	data = append(data, "TYPE,CONTENT\n"...)
	for i := 0; i < SampleSize+5; i++ {
		data = append(data, "task,x"+string(rune('a'+i%26))+string(rune('a'+i/26))+"\n"...)
	}
	res, err := Plan(context.Background(), openStore(t), []Source{TodoistCSV{FileName: "s.csv", Data: data}}, Target{Mode: "file"}, Options{}, false)
	if err != nil || len(res.Sample) != SampleSize || res.Total != SampleSize+5 {
		t.Fatalf("%v %d %d", err, len(res.Sample), res.Total)
	}
}

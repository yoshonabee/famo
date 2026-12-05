package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"famo/internal/tasks"
)

func seededDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "famo.db")
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Create(t.Context(), tasks.CreateInput{Title: "任務, \"one\""}); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExportAndImportCommands(t *testing.T) {
	db := seededDB(t)
	dir := t.TempDir()
	jsonPath, csvPath := filepath.Join(dir, "out.json"), filepath.Join(dir, "out.csv")
	var out bytes.Buffer
	if err := runExport(t.Context(), []string{"--db", db, "--format", "json", "-o", jsonPath}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runExport(t.Context(), []string{"-db", db, "-format", "csv", "-o", csvPath}, &out); err != nil {
		t.Fatal(err)
	}
	csv, err := os.ReadFile(csvPath)
	if err != nil || !bytes.HasPrefix(csv, []byte("\xEF\xBB\xBFid,title,")) || !strings.Contains(string(csv), `"任務, ""one"""`) {
		t.Fatalf("csv: %q, %v", csv, err)
	}
	if info, err := os.Stat(jsonPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("json file: %v, %v", info, err)
	}
	var stdout bytes.Buffer
	if err := runExport(t.Context(), []string{"--db", db, "--format", "json", "-o", "-"}, &stdout); err != nil || !json.Valid(stdout.Bytes()) {
		t.Fatalf("stdout export: %v", err)
	}

	target := filepath.Join(t.TempDir(), "target.db")
	empty, err := tasks.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	empty.Close()
	var summary tasks.ImportSummary
	run := func(args ...string) {
		out.Reset()
		if err := runImport(t.Context(), append([]string{"--db", target, "--file", jsonPath}, args...), &out); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
			t.Fatal(err)
		}
	}
	run("--dry-run")
	if !summary.DryRun || summary.Tasks.Created != 1 {
		t.Fatalf("dry run: %+v", summary)
	}
	run()
	run()
	if summary.Tasks.Created != 0 || summary.Tasks.Matched != 1 {
		t.Fatalf("repeat import: %+v", summary)
	}
}

func TestExportCommandErrors(t *testing.T) {
	db := seededDB(t)
	missing := filepath.Join(t.TempDir(), "nope.db")
	for name, args := range map[string][]string{
		"no output":  {"--db", db, "--format", "json"},
		"bad format": {"--db", db, "--format", "xml", "-o", filepath.Join(t.TempDir(), "x")},
		"missing db": {"--db", missing, "--format", "json", "-o", filepath.Join(t.TempDir(), "x")},
		"extra args": {"--db", db, "-o", "x", "extra"},
		"unwritable": {"--db", db, "-o", filepath.Join(t.TempDir(), "missing-dir", "x.json")},
	} {
		if err := runExport(t.Context(), args, new(bytes.Buffer)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("a mistyped path created a database")
	}
}

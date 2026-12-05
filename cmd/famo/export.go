package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"famo/internal/buildinfo"
	"famo/internal/tasks"
)

const exportUsage = "用法：famo export --db PATH --format json|csv -o FILE [--include-deleted]"
const importUsage = "用法：famo import --db PATH --file FILE [--mode merge|new] [--settings] [--dry-run]"

func openExistingStore(path string) (*tasks.Store, error) {
	// Do not create an empty database when the path is mistyped.
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("找不到資料庫：%w", err)
	}
	return tasks.Open(path)
}

func runExport(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("famo export", flag.ContinueOnError)
	db := flags.String("db", "", "SQLite 資料庫路徑")
	format := flags.String("format", "json", "json 或 csv")
	output := flags.String("o", "", "輸出檔案，- 表示標準輸出")
	flags.StringVar(output, "output", "", "同 -o")
	deleted := flags.Bool("include-deleted", false, "包含最近刪除的任務")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *db == "" || *output == "" {
		return errors.New(exportUsage)
	}
	if *format != tasks.ExportJSON && *format != tasks.ExportCSV {
		return fmt.Errorf("--format 須為 json 或 csv。%s", exportUsage)
	}
	store, err := openExistingStore(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	opts := tasks.ExportOptions{IncludeDeleted: *deleted, AppVersion: buildinfo.Version()}
	if *output == "-" {
		return store.Export(ctx, stdout, *format, opts)
	}
	return store.ExportFile(ctx, *output, *format, opts)
}

func runImport(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("famo import", flag.ContinueOnError)
	db := flags.String("db", "", "SQLite 資料庫路徑")
	path := flags.String("file", "", "famo-export JSON 檔案，- 表示標準輸入")
	mode := flags.String("mode", tasks.ImportMerge, "merge：略過已存在的 ID；new：全部當作新資料")
	settings := flags.Bool("settings", false, "同時還原 Agent 工作區設定")
	dryRun := flags.Bool("dry-run", false, "只顯示結果，不寫入")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *db == "" || *path == "" {
		return errors.New(importUsage)
	}
	var in io.Reader = os.Stdin
	if *path != "-" {
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		in = file
	}
	store, err := openExistingStore(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	summary, err := store.ImportExport(ctx, in, tasks.ImportOptions{Mode: *mode, Settings: *settings, DryRun: *dryRun})
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(summary)
}

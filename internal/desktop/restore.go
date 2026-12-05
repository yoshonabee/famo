package desktop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"famo/internal/syncclient"
	"famo/internal/tasks"
)

// RestoreError carries a stable code so the UI can show a localized message.
// The text form is "[code:arg:arg] message" and is parsed by the web UI.
type RestoreError struct {
	Code    string
	Args    []int
	Message string
}

func (e *RestoreError) Error() string {
	code := e.Code
	for _, arg := range e.Args {
		code += ":" + strconv.Itoa(arg)
	}
	return "[" + code + "] " + e.Message
}

func restoreError(code, message string, args ...int) error {
	return &RestoreError{Code: code, Args: args, Message: message}
}

// RestoreOutcome describes a finished database replacement.
type RestoreOutcome struct {
	SafetyCopy  string `json:"safety_copy"`
	SyncEnabled bool   `json:"sync_enabled"`
}

// safetyCopyPath names a copy of the current database next to it.
func safetyCopyPath(dbPath string, now time.Time) string {
	base := strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath))
	return filepath.Join(filepath.Dir(dbPath), base+"-before-restore-"+now.Format("20060102-150405")+".db")
}

// uniqueSafetyCopyPath avoids overwriting an earlier copy made in the same second.
func uniqueSafetyCopyPath(dbPath string, now time.Time) string {
	path := safetyCopyPath(dbPath, now)
	for n := 2; ; n++ {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path
		}
		path = strings.TrimSuffix(safetyCopyPath(dbPath, now), ".db") + "-" + strconv.Itoa(n) + ".db"
	}
}

// inspectRestoreCandidate validates a downloaded database and checks that it
// can be combined with the current sync configuration.
func (b *Backend) inspectRestoreCandidate(ctx context.Context, candidate string) (tasks.BackupInspection, error) {
	inspection, err := tasks.InspectBackup(ctx, candidate)
	var tooNew *tasks.BackupTooNewError
	switch {
	case errors.As(err, &tooNew):
		return inspection, restoreError("schema_too_new",
			fmt.Sprintf("此備份由較新版本的 Famo 建立（資料庫版本 %d，此版本最高支援 %d），請先更新 Famo 後再還原。", tooNew.Version, tooNew.Supported),
			tooNew.Version, tooNew.Supported)
	case err != nil && ctx.Err() != nil:
		return inspection, ctx.Err()
	case err != nil:
		return inspection, restoreError("invalid_backup", "這不是有效的 Famo 備份檔，或檔案已損毀。目前的資料沒有變更。")
	}
	config, ok, err := b.readSyncConfig()
	if err != nil {
		return inspection, err
	}
	if ok && inspection.Sync != nil {
		origin, err := config.Origin()
		if err != nil {
			return inspection, err
		}
		if inspection.Sync.URL != origin || inspection.Sync.Account != config.Account {
			return inspection, restoreError("sync_mismatch",
				"此備份綁定另一個同步位址或帳號，還原後將無法與目前的同步設定搭配。請先在設定中移除或更換同步，再還原。目前的資料沒有變更。")
		}
	}
	return inspection, nil
}

// SyncConfigured reports whether a sync configuration file exists.
func (b *Backend) SyncConfigured() bool {
	_, ok, err := b.readSyncConfig()
	return ok || err != nil
}

func (b *Backend) readSyncConfig() (syncclient.Config, bool, error) {
	path := b.cfg.syncConfigPath()
	if path == "" {
		return syncclient.Config{}, false, nil
	}
	config, err := syncclient.ReadConfig(path)
	if errors.Is(err, os.ErrNotExist) {
		return syncclient.Config{}, false, nil
	}
	return config, err == nil, err
}

// ReplaceDatabase swaps the database for the validated file at candidate,
// which must be on the same filesystem as the database.
//
// Order of operations: validate and upgrade the candidate while the app keeps
// running; stop background sync; block requests; copy the current database
// to a timestamped safety file; close the store; rename the candidate over the
// database in one atomic step; reopen. If the new file cannot be opened, the
// safety copy is moved back. The sync cursor and outbox are never edited: they
// come from the restored snapshot, so sync resumes from where that snapshot
// stopped and surfaces differences as ordinary conflicts.
func (b *Backend) ReplaceDatabase(ctx context.Context, candidate string) (RestoreOutcome, error) {
	if _, err := b.inspectRestoreCandidate(ctx, candidate); err != nil {
		return RestoreOutcome{}, err
	}
	if err := tasks.UpgradeDatabase(candidate); err != nil {
		return RestoreOutcome{}, restoreError("invalid_backup", "無法開啟此備份。目前的資料沒有變更。")
	}
	if err := removeSidecars(candidate); err != nil {
		return RestoreOutcome{}, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return RestoreOutcome{}, errors.New("Famo 已關閉")
	}
	if b.stopSync != nil {
		b.stopSync()
		b.stopSync = nil
	}
	outcome, err := b.swapDatabase(ctx, candidate)
	// Resume sync on whichever database is open now.
	if syncErr := b.startSync(b.cfg); syncErr != nil {
		b.setSyncPhase(syncclient.StatusError)
		log.Printf("Sync: %v", syncErr)
	}
	if err == nil {
		outcome.SyncEnabled = b.stopSync != nil
		if b.onTasksChanged != nil {
			b.onTasksChanged()
		}
	}
	return outcome, err
}

func (b *Backend) swapDatabase(ctx context.Context, candidate string) (RestoreOutcome, error) {
	b.swap.Lock()
	defer b.swap.Unlock()
	old := b.store.Load()
	safety := uniqueSafetyCopyPath(b.dbPath, time.Now())
	if err := tasks.BackupDatabase(ctx, b.dbPath, safety); err != nil {
		return RestoreOutcome{}, restoreError("safety_copy_failed", "無法建立目前資料庫的安全副本，已取消還原。目前的資料沒有變更。")
	}
	if err := old.Close(); err != nil {
		reopenStore(b, b.dbPath)
		return RestoreOutcome{}, fmt.Errorf("無法關閉目前的資料庫：%w", err)
	}
	if err := removeSidecars(b.dbPath); err != nil {
		reopenStore(b, b.dbPath)
		return RestoreOutcome{}, err
	}
	if err := os.Rename(candidate, b.dbPath); err != nil {
		reopenStore(b, b.dbPath)
		return RestoreOutcome{}, fmt.Errorf("無法替換資料庫：%w", err)
	}
	store, err := tasks.Open(b.dbPath)
	if err != nil {
		// Put the previous data back from the safety copy.
		if rollbackErr := b.rollback(safety); rollbackErr != nil {
			return RestoreOutcome{}, fmt.Errorf("還原失敗且無法復原，請從安全副本 %s 手動還原：%w", safety, errors.Join(err, rollbackErr))
		}
		return RestoreOutcome{}, fmt.Errorf("還原失敗，已復原原本的資料：%w", err)
	}
	b.store.Store(store)
	b.useStore(store)
	b.reconcileAPI(store)
	return RestoreOutcome{SafetyCopy: safety}, nil
}

// rollback replaces the database with a copy of the safety file.
func (b *Backend) rollback(safety string) error {
	if err := removeSidecars(b.dbPath); err != nil {
		return err
	}
	temp, err := copyToTemp(safety, filepath.Dir(b.dbPath))
	if err != nil {
		return err
	}
	if err := os.Rename(temp, b.dbPath); err != nil {
		os.Remove(temp)
		return err
	}
	store, err := tasks.Open(b.dbPath)
	if err != nil {
		return err
	}
	b.store.Store(store)
	b.useStore(store)
	return nil
}

func reopenStore(b *Backend, path string) {
	if store, err := tasks.Open(path); err == nil {
		b.store.Store(store)
		b.useStore(store)
	} else {
		log.Printf("無法重新開啟資料庫：%v", err)
	}
}

// reconcileAPI applies the restored Agent API preference to the running app.
func (b *Backend) reconcileAPI(store *tasks.Store) {
	if !b.cfg.UseAPIPreference {
		return
	}
	enabled, err := store.AgentAPIEnabled(context.Background())
	if err != nil {
		log.Printf("Agent API：%v", err)
		return
	}
	switch {
	case enabled && b.api == nil:
		listener, err := listenAPI(b.apiAddr)
		if err == nil {
			if err = b.startAPI(listener); err != nil {
				listener.Close()
			}
		}
		if err != nil {
			log.Printf("Agent API：%v", err)
		}
	case !enabled && b.api != nil:
		if err := b.stopAPI(); err != nil {
			log.Printf("Agent API：%v", err)
		}
	}
}

func removeSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyToTemp(source, dir string) (string, error) {
	data, err := os.ReadFile(source)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".famo-rollback-*.db")
	if err != nil {
		return "", err
	}
	_, werr := file.Write(data)
	if err := errors.Join(werr, file.Sync(), file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

const staleRestoreAge = time.Hour

// removeStaleRestoreFiles deletes temporary downloads left by an interrupted
// restore. Safety copies are never matched and are kept until the user
// deletes them.
func removeStaleRestoreFiles(dbPath string, now time.Time) {
	dir := filepath.Dir(dbPath)
	matches, err := filepath.Glob(filepath.Join(dir, ".famo-restore-*.db"))
	if err != nil {
		return
	}
	for _, path := range matches {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) < staleRestoreAge {
			continue
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("無法清除過期的還原暫存檔 %s：%v", path+suffix, err)
			}
		}
	}
}

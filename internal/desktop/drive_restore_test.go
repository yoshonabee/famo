package desktop

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"famo/internal/tasks"
	"golang.org/x/oauth2"
)

// makeDatabase creates a database containing one task per title, optionally
// bound to a sync destination, and returns its path.
func makeDatabase(t *testing.T, dir, name string, titles []string, bind string, cursor int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if bind != "" {
		if err := store.BindSync(t.Context(), bind, "personal"); err != nil {
			t.Fatal(err)
		}
	}
	for _, title := range titles {
		if _, err := store.Create(t.Context(), tasks.CreateInput{Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if bind != "" {
		execSQL(t, path, fmt.Sprintf("UPDATE sync_binding SET cursor=%d WHERE id=1", cursor))
	}
	return path
}

func execSQL(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

func snapshotOf(t *testing.T, source string) []byte {
	t.Helper()
	copyPath := filepath.Join(t.TempDir(), "snapshot.db")
	if err := tasks.BackupDatabase(t.Context(), source, copyPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func titlesIn(t *testing.T, store *tasks.Store) []string {
	t.Helper()
	list, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, task := range list {
		out = append(out, task.Title)
	}
	return out
}

type fakeDrive struct {
	*httptest.Server
	files     map[string][]byte
	pages     atomic.Int32
	downloads atomic.Int32
}

// newFakeDrive serves two list pages and media downloads, and rejects any
// request without the bearer token.
func newFakeDrive(t *testing.T, files map[string][]byte) *fakeDrive {
	t.Helper()
	d := &fakeDrive{files: files}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-access" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/files")
		id = strings.TrimPrefix(id, "/")
		if id == "" {
			query := r.URL.Query()
			if !strings.Contains(query.Get("q"), "trashed=false") || !strings.Contains(query.Get("q"), "famo-backup-") ||
				!strings.Contains(query.Get("fields"), "appProperties") {
				t.Errorf("unexpected list query %q fields %q", query.Get("q"), query.Get("fields"))
			}
			d.pages.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if query.Get("pageToken") == "" {
				fmt.Fprint(w, `{"nextPageToken":"page-2","files":[
					{"id":"new1","name":"famo-backup-20261102-100000.000Z.db","size":"4096","createdTime":"2026-11-02T10:00:00.000Z","appProperties":{"famoVersion":"0.2.0"}},
					{"id":"other","name":"holiday-photos.db","size":"1","createdTime":"2026-11-03T10:00:00.000Z"},
					{"id":"bad/id","name":"famo-backup-x.db","size":"1","createdTime":"2026-11-03T10:00:00.000Z"}]}`)
				return
			}
			fmt.Fprint(w, `{"files":[
				{"id":"old1","name":"famo-backup-20261001-090000.000Z.db","size":"2048","createdTime":"2026-10-01T09:00:00.000Z"}]}`)
			return
		}
		if r.URL.Query().Get("alt") != "media" {
			http.NotFound(w, r)
			return
		}
		data, ok := d.files[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		d.downloads.Add(1)
		w.Write(data)
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDrive) client() driveClient {
	client := googleDriveClient()
	client.filesURL = d.URL + "/files"
	return client
}

var testToken = &oauth2.Token{AccessToken: "test-access", TokenType: "Bearer"}

func TestDriveListsOnlyFamoBackupsNewestFirst(t *testing.T) {
	drive := newFakeDrive(t, nil)
	backups, err := drive.client().list(t.Context(), testToken)
	if err != nil {
		t.Fatal(err)
	}
	if drive.pages.Load() != 2 || len(backups) != 2 {
		t.Fatalf("pages=%d backups=%+v", drive.pages.Load(), backups)
	}
	first, second := backups[0], backups[1]
	if first.ID != "new1" || first.Size != 4096 || first.AppVersion != "0.2.0" || first.CreatedAt != "2026-11-02T10:00:00Z" {
		t.Fatalf("unexpected first backup: %+v", first)
	}
	if second.ID != "old1" || second.AppVersion != "" {
		t.Fatalf("unexpected second backup: %+v", second)
	}
	if _, err := (driveClient{http: drive.Client(), filesURL: drive.URL + "/files"}).list(t.Context(), &oauth2.Token{AccessToken: "wrong"}); err == nil ||
		!strings.Contains(err.Error(), "授權已失效") {
		t.Fatalf("listing with a bad token: %v", err)
	}
}

func TestDriveDownloadStaysPrivateAndRefusesBadIDs(t *testing.T) {
	payload := []byte("backup bytes")
	drive := newFakeDrive(t, map[string][]byte{"file1": payload})
	dir := t.TempDir()
	path, err := drive.client().download(t.Context(), testToken, "file1", dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir {
		t.Fatalf("download left the target directory: %s", path)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("download permissions: %v %v", info, err)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, payload) {
		t.Fatal("downloaded bytes differ")
	}
	if _, err := drive.client().download(t.Context(), testToken, "../files", dir); err == nil {
		t.Fatal("accepted a path-like file ID")
	}
	if _, err := drive.client().download(t.Context(), testToken, "missing", dir); err == nil || !strings.Contains(err.Error(), "找不到") {
		t.Fatalf("missing backup: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("failed downloads left files behind: %v", entries)
	}
}

func TestDriveDownloadRedirectsOnlyToGoogleHosts(t *testing.T) {
	var leaked atomic.Bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
	}))
	defer evil.Close()
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer drive.Close()
	client := googleDriveClient()
	client.filesURL = drive.URL + "/files"
	if _, err := client.download(t.Context(), testToken, "file1", t.TempDir()); err == nil {
		t.Fatal("followed a redirect to a non-Google host")
	}
	if leaked.Load() {
		t.Fatal("redirect target was contacted")
	}
}

type restoreFixture struct {
	dir     string
	dbPath  string
	backend *Backend
	drive   *fakeDrive
}

func newRestoreFixture(t *testing.T, current, backups map[string][]string, files map[string][]byte, syncConfig string) *restoreFixture {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{DBPath: filepath.Join(dir, "famo.db")}
	if syncConfig != "" {
		cfg.SyncConfigPath = filepath.Join(dir, "famo-sync.json")
		if err := os.WriteFile(cfg.SyncConfigPath, []byte(syncConfig), 0600); err != nil {
			t.Fatal(err)
		}
	}
	backend, err := Start(cfg, fstest.MapFS{"index.html": {Data: []byte("<html>Famo</html>")}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { backend.Close() })
	return &restoreFixture{dir: dir, dbPath: cfg.DBPath, backend: backend, drive: newFakeDrive(t, files)}
}

func (f *restoreFixture) addTask(t *testing.T, title string) {
	t.Helper()
	if _, err := f.backend.store.Load().Create(t.Context(), tasks.CreateInput{Title: title}); err != nil {
		t.Fatal(err)
	}
}

func (f *restoreFixture) leftovers(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestDriveRestoreSwapsDatabaseAndKeepsSafetyCopy(t *testing.T) {
	source := t.TempDir()
	backupPath := makeDatabase(t, source, "backup.db", []string{"from backup A", "from backup B"}, "", 0)
	f := newRestoreFixture(t, nil, nil, map[string][]byte{"good": snapshotOf(t, backupPath)}, "")
	f.addTask(t, "local only")
	serverBefore := f.backend.Handler()

	outcome, err := f.drive.client().restore(t.Context(), testToken, "good", f.backend)
	if err != nil {
		t.Fatal(err)
	}
	if got := titlesIn(t, f.backend.store.Load()); len(got) != 2 || got[0] != "from backup A" && got[1] != "from backup A" {
		t.Fatalf("restored tasks = %v", got)
	}
	if filepath.Dir(outcome.SafetyCopy) != f.dir || !strings.HasPrefix(filepath.Base(outcome.SafetyCopy), "famo-before-restore-") {
		t.Fatalf("safety copy %q is not next to the database", outcome.SafetyCopy)
	}
	safety, err := tasks.Open(outcome.SafetyCopy)
	if err != nil {
		t.Fatal(err)
	}
	defer safety.Close()
	if got := titlesIn(t, safety); len(got) != 1 || got[0] != "local only" {
		t.Fatalf("safety copy holds %v, want the pre-restore data", got)
	}
	for _, name := range f.leftovers(t) {
		if strings.HasPrefix(name, ".famo-") {
			t.Fatalf("temporary file left behind: %s", name)
		}
	}

	// The already-handed-out handler serves the restored data over HTTP.
	if f.backend.Handler() == nil || serverBefore == nil {
		t.Fatal("handler missing")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "wails://localhost/api/tasks", nil)
	r.Header.Set("Origin", "wails://localhost")
	r.Header.Set("Content-Type", "application/json")
	serverBefore.ServeHTTP(w, r)
	var listed []tasks.Task
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &listed) != nil || len(listed) != 2 {
		t.Fatalf("API after restore: %d %s", w.Code, w.Body)
	}
	// The Agent API authenticates against the restored database.
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/tasks", nil)
	r.Header.Set("Authorization", "Bearer "+agentToken(t, f.backend))
	f.backend.external.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("Agent API after restore: %d %s", w.Code, w.Body)
	}
	// New writes land in the restored database.
	f.addTask(t, "after restore")
	if got := titlesIn(t, f.backend.store.Load()); len(got) != 3 {
		t.Fatalf("writes after restore: %v", got)
	}
}

func TestDriveRestoreRefusesBadFilesAndChangesNothing(t *testing.T) {
	source := t.TempDir()
	good := snapshotOf(t, makeDatabase(t, source, "good.db", []string{"x"}, "", 0))
	newer := makeDatabase(t, source, "newer.db", []string{"x"}, "", 0)
	execSQL(t, newer, fmt.Sprintf("PRAGMA user_version=%d", tasks.SupportedSchemaVersion+1))
	wrong := filepath.Join(source, "wrong.db")
	execSQL(t, wrong, fmt.Sprintf("CREATE TABLE notes(x); PRAGMA user_version=%d", tasks.SupportedSchemaVersion))
	corrupt := append([]byte(nil), good...)
	for i := 4096; i < len(corrupt) && i < 4096+512; i++ {
		corrupt[i] ^= 0xFF
	}
	read := func(path string) []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	f := newRestoreFixture(t, nil, nil, map[string][]byte{
		"garbage": []byte("this is not a database at all, just text padding padding padding"),
		"corrupt": corrupt,
		"newer":   read(newer),
		"wrong":   read(wrong),
		"empty":   {},
	}, "")
	f.addTask(t, "keep me")
	before := f.leftovers(t)

	for id, want := range map[string]string{
		"garbage": "invalid_backup", "corrupt": "invalid_backup", "wrong": "invalid_backup", "empty": "invalid_backup",
		"newer": "schema_too_new",
	} {
		_, err := f.drive.client().restore(t.Context(), testToken, id, f.backend)
		var restoreErr *RestoreError
		if !errors.As(err, &restoreErr) || restoreErr.Code != want {
			t.Fatalf("%s: error = %v, want code %s", id, err, want)
		}
		if id == "newer" {
			wantText := fmt.Sprintf("[schema_too_new:%d:%d]", tasks.SupportedSchemaVersion+1, tasks.SupportedSchemaVersion)
			if !strings.HasPrefix(err.Error(), wantText) || !strings.Contains(err.Error(), "更新 Famo") {
				t.Fatalf("newer schema message = %q", err)
			}
		}
		if got := titlesIn(t, f.backend.store.Load()); len(got) != 1 || got[0] != "keep me" {
			t.Fatalf("%s: live data changed: %v", id, got)
		}
		if names := f.leftovers(t); strings.Join(names, ",") != strings.Join(before, ",") {
			t.Fatalf("%s: files changed %v -> %v", id, before, names)
		}
	}
}

func TestReplaceDatabaseKeepsRestoredSyncStateAndRefusesOtherDestination(t *testing.T) {
	// Keep the sync runner away from the macOS Keychain.
	t.Setenv("FAMO_SYNC_LOCAL_TOKEN", "test-loopback-token")
	config := `{"url":"http://127.0.0.1:9","account":"personal"}`
	source := t.TempDir()
	same := makeDatabase(t, source, "same.db", []string{"older"}, "http://127.0.0.1:9", 5)
	other := makeDatabase(t, source, "other.db", []string{"elsewhere"}, "http://127.0.0.1:10", 9)
	unbound := makeDatabase(t, source, "unbound.db", []string{"never synced"}, "", 0)
	f := newRestoreFixture(t, nil, nil, map[string][]byte{
		"same": snapshotOf(t, same), "other": snapshotOf(t, other), "unbound": snapshotOf(t, unbound),
	}, config)
	if !f.backend.SyncConfigured() {
		t.Fatal("sync configuration not detected")
	}
	if _, err := f.backend.store.Load().SyncStatus(t.Context()); err != nil {
		t.Fatal(err)
	}

	_, err := f.drive.client().restore(t.Context(), testToken, "other", f.backend)
	var restoreErr *RestoreError
	if !errors.As(err, &restoreErr) || restoreErr.Code != "sync_mismatch" {
		t.Fatalf("restoring another destination's snapshot: %v", err)
	}
	status, err := f.backend.store.Load().SyncStatus(t.Context())
	if err != nil || status.URL != "http://127.0.0.1:9" {
		t.Fatalf("refused restore changed the binding: %+v %v", status, err)
	}

	outcome, err := f.drive.client().restore(t.Context(), testToken, "same", f.backend)
	if err != nil || !outcome.SyncEnabled {
		t.Fatalf("restoring a matching snapshot: %+v %v", outcome, err)
	}
	status, err = f.backend.store.Load().SyncStatus(t.Context())
	if err != nil || status.Cursor != 5 || status.URL != "http://127.0.0.1:9" {
		t.Fatalf("sync state after restore = %+v, %v; the snapshot's own cursor must be kept", status, err)
	}
	if f.backend.stopSync == nil {
		t.Fatal("sync did not resume after restore")
	}
	// A snapshot that predates sync is accepted; the runner binds it on resume.
	if _, err := f.drive.client().restore(t.Context(), testToken, "unbound", f.backend); err != nil {
		t.Fatalf("restoring a snapshot without a sync binding: %v", err)
	}
	status, err = f.backend.store.Load().SyncStatus(t.Context())
	if err != nil || status.URL != "http://127.0.0.1:9" || status.Cursor != 0 || status.Pending != 1 {
		t.Fatalf("binding an unbound snapshot = %+v, %v", status, err)
	}
}

func TestReplaceDatabaseRollsBackWhenNewFileCannotOpen(t *testing.T) {
	f := newRestoreFixture(t, nil, nil, nil, "")
	f.addTask(t, "survivor")
	// Passes inspection and upgrade but cannot be opened afterwards: a directory
	// cannot be renamed over a file, which exercises the early failure path.
	bad := filepath.Join(f.dir, "candidate.db")
	if err := os.Mkdir(bad, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.backend.ReplaceDatabase(t.Context(), bad); err == nil {
		t.Fatal("restore accepted a directory")
	}
	if got := titlesIn(t, f.backend.store.Load()); len(got) != 1 || got[0] != "survivor" {
		t.Fatalf("data after failed restore: %v", got)
	}
	f.addTask(t, "still writable")
}

func TestRollbackRestoresSafetyCopy(t *testing.T) {
	f := newRestoreFixture(t, nil, nil, nil, "")
	f.addTask(t, "original")
	safety := safetyCopyPath(f.dbPath, time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC))
	if filepath.Base(safety) != "famo-before-restore-20261205-103000.db" {
		t.Fatalf("safety name = %s", safety)
	}
	if err := tasks.BackupDatabase(t.Context(), f.dbPath, safety); err != nil {
		t.Fatal(err)
	}
	if err := f.backend.store.Load().Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.dbPath, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.backend.rollback(safety); err != nil {
		t.Fatal(err)
	}
	if got := titlesIn(t, f.backend.store.Load()); len(got) != 1 || got[0] != "original" {
		t.Fatalf("rollback restored %v", got)
	}
}

func TestVersionFromInfoPlist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Info.plist")
	if got := versionFromInfoPlist(path); got != "dev" {
		t.Fatalf("missing plist = %q", got)
	}
	if err := os.WriteFile(path, []byte("<dict>\n  <key>CFBundleShortVersionString</key><string>1.4.2</string>\n</dict>"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := versionFromInfoPlist(path); got != "1.4.2" {
		t.Fatalf("version = %q", got)
	}
}

func TestDriveRestoreUpgradesOlderSchema(t *testing.T) {
	source := t.TempDir()
	older := makeDatabase(t, source, "older.db", []string{"old task"}, "", 0)
	execSQL(t, older, "PRAGMA user_version=7")
	data, err := os.ReadFile(older)
	if err != nil {
		t.Fatal(err)
	}
	f := newRestoreFixture(t, nil, nil, map[string][]byte{"older": data}, "")
	if _, err := f.drive.client().restore(t.Context(), testToken, "older", f.backend); err != nil {
		t.Fatal(err)
	}
	if got := titlesIn(t, f.backend.store.Load()); len(got) != 1 || got[0] != "old task" {
		t.Fatalf("restored tasks = %v", got)
	}
	var version int
	db, err := sql.Open("sqlite", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != tasks.SupportedSchemaVersion {
		t.Fatalf("schema version after restore = %d, %v", version, err)
	}
}

func TestStartRemovesOnlyStaleRestoreTempFiles(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	touch := func(name string, mtime time.Time) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".famo-restore-old.db", ".famo-restore-old.db-wal", ".famo-restore-old.db-shm"} {
		touch(name, old)
	}
	touch(".famo-restore-fresh.db", time.Now().Add(-5*time.Minute))
	touch("famo-before-restore-20200101-000000.db", old)
	touch("notes.db", old)
	b, err := Start(Config{DBPath: filepath.Join(dir, "famo.db")}, fstest.MapFS{"index.html": {Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for name, want := range map[string]bool{
		".famo-restore-old.db": false, ".famo-restore-old.db-wal": false, ".famo-restore-old.db-shm": false,
		".famo-restore-fresh.db": true, "famo-before-restore-20200101-000000.db": true, "notes.db": true,
	} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Fatalf("%s exists = %v, want %v", name, err == nil, want)
		}
	}
}

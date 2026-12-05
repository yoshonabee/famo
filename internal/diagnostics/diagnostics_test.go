package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCrashSink struct {
	mu      sync.Mutex
	reports []Report
}

func (f *fakeCrashSink) SendCrash(_ context.Context, r Report) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, r)
	return nil
}

func (f *fakeCrashSink) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reports)
}

type fakeStatsSink struct{ payloads []StatsPayload }

func (f *fakeStatsSink) SendStats(_ context.Context, p StatsPayload) error {
	f.payloads = append(f.payloads, p)
	return nil
}

func newManager(t *testing.T, crash CrashSink, stats StatsSink) *Manager {
	t.Helper()
	m, err := New(Options{Dir: t.TempDir(), CrashSink: crash, StatsSink: stats, Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestScrubText(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := map[string]string{
		"open " + home + "/project/x.go failed":                         "open ~/project/x.go failed",
		"/Users/alice/Library/Application Support/Famo/famo.db":         "~/Library/Application Support/Famo/famo.db",
		"/home/bob/.local/share/famo":                                   "~/.local/share/famo",
		`C:\Users\carol\AppData\famo.db`:                                `~\AppData\famo.db`,
		"contact me@example.com now":                                    "contact <email> now",
		"fetch https://example.com/a/b?token=1 failed":                  "fetch <url> failed",
		"goroutine at /Users/dev/go/src/famo/internal/tasks/store.go:9": "goroutine at ~/go/src/famo/internal/tasks/store.go:9",
	}
	for in, want := range cases {
		if got := ScrubText(in); got != want {
			t.Errorf("ScrubText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrubMessageDropsQuotedText(t *testing.T) {
	got := ScrubMessage(`failed to save "Buy milk for Alice" in 'Home board'`)
	if strings.Contains(got, "milk") || strings.Contains(got, "Home") || !strings.Contains(got, "<str>") {
		t.Fatalf("quoted text survived: %q", got)
	}
}

func TestScrubStackKeepsAssetNameOnly(t *testing.T) {
	stack := "TypeError: x\n    at f (http://127.0.0.1:8787/assets/index-abc123.js:1:2345)\n    at g (https://evil.example/page?q=secret)"
	got := ScrubStack(stack)
	if !strings.Contains(got, "(/assets/index-abc123.js:1:2345)") {
		t.Fatalf("asset frame lost: %q", got)
	}
	if strings.Contains(got, "127.0.0.1") || strings.Contains(got, "secret") || strings.Contains(got, "evil") {
		t.Fatalf("URL survived: %q", got)
	}
}

func TestTruncateKeepsValidUTF8(t *testing.T) {
	got := Truncate("日本語", 4)
	if got != "日…" {
		t.Fatalf("got %q", got)
	}
}

func TestBucket(t *testing.T) {
	for n, want := range map[int]string{0: "0", 1: "1", 2: "2-5", 5: "2-5", 6: "6-20", 20: "6-20", 21: "21-100", 100: "21-100", 101: ">100"} {
		if got := Bucket(n); got != want {
			t.Errorf("Bucket(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestRotatingLogRotatesAndCapsFiles(t *testing.T) {
	dir := t.TempDir()
	log := &RotatingLog{Path: filepath.Join(dir, "crash.log"), MaxBytes: 100, Keep: 2}
	for i := 0; i < 10; i++ {
		if err := log.Write([]byte(fmt.Sprintf("%d%s\n", i, strings.Repeat("x", 59)))); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	var total int64
	for _, e := range entries {
		names = append(names, e.Name())
		info, _ := e.Info()
		if info.Size() > 100 {
			t.Errorf("%s is %d bytes, over the cap", e.Name(), info.Size())
		}
		total += info.Size()
	}
	if len(names) != 3 {
		t.Fatalf("want crash.log plus 2 backups, got %v", names)
	}
	current, _ := os.ReadFile(filepath.Join(dir, "crash.log"))
	if !strings.HasPrefix(string(current), "9") {
		t.Fatalf("newest entry is not in crash.log: %q", current)
	}
	if total > 300 {
		t.Fatalf("total %d exceeds bound", total)
	}
	if _, err := os.Stat(filepath.Join(dir, "crash.log.3")); err == nil {
		t.Fatal("backup beyond Keep exists")
	}
}

func TestRotatingLogTruncatesOversizedEntry(t *testing.T) {
	log := &RotatingLog{Path: filepath.Join(t.TempDir(), "c.log"), MaxBytes: 10, Keep: 1}
	if err := log.Write([]byte(strings.Repeat("a", 50))); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log.Path)
	if len(data) != 10 {
		t.Fatalf("size %d", len(data))
	}
}

func TestCaptureAlwaysWritesScrubbedLocalLogWithoutConsent(t *testing.T) {
	sink := &fakeCrashSink{}
	m := newManager(t, sink, nil)
	m.Capture(Crash{Kind: "panic", Type: "*errors.errorString", Detail: "boom at /Users/zed/x for zed@example.com", Stack: "at /Users/zed/go/f.go:1"})
	data, err := os.ReadFile(filepath.Join(m.LogDir(), "crash.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if strings.Contains(log, "zed") || !strings.Contains(log, "~/x") || !strings.Contains(log, "<email>") {
		t.Fatalf("log not scrubbed: %s", log)
	}
	m.wg.Wait()
	if sink.count() != 0 {
		t.Fatal("report sent without consent")
	}
}

func TestCrashNotSentWhenConsentOff(t *testing.T) {
	sink := &fakeCrashSink{}
	m := newManager(t, sink, &fakeStatsSink{})
	if err := m.SetUsageStatistics(true); err != nil { // other category must not enable crashes
		t.Fatal(err)
	}
	m.Capture(Crash{Kind: "panic", Type: "T"})
	m.wg.Wait()
	if sink.count() != 0 {
		t.Fatal("crash sent while crash reporting is off")
	}
}

func TestCrashSentOnlyWithConsentAndSink(t *testing.T) {
	sink := &fakeCrashSink{}
	m := newManager(t, sink, nil)
	if err := m.SetCrashReporting(true); err != nil {
		t.Fatal(err)
	}
	m.Capture(Crash{Kind: "frontend_error", Type: "TypeError", Message: `bad "Secret Task" see https://x.example/p mail a@b.co`, Stack: "at /Users/q/f.js"})
	m.wg.Wait()
	if sink.count() != 1 {
		t.Fatalf("got %d reports", sink.count())
	}
	r := sink.reports[0]
	for _, bad := range []string{"Secret", "x.example", "a@b.co", "/Users/q"} {
		if strings.Contains(r.Message+r.Stack, bad) {
			t.Errorf("report leaks %q: %+v", bad, r)
		}
	}
	if r.Version != "1.2.3" || r.OS == "" {
		t.Errorf("missing metadata: %+v", r)
	}

	unconfigured := newManager(t, nil, nil)
	if err := unconfigured.SetCrashReporting(true); err != ErrUnavailable {
		t.Fatalf("consent accepted without a sink: %v", err)
	}
	unconfigured.Capture(Crash{Kind: "panic", Type: "T"}) // must not panic or dial anything
	unconfigured.wg.Wait()
}

func TestPanicMessageOnlyForRuntimeErrors(t *testing.T) {
	var slice []int
	func() {
		defer func() {
			c := panicCrash(recover(), false)
			if c.Message == "" || c.Type != "runtime.boundsError" {
				t.Errorf("runtime error: %+v", c)
			}
		}()
		_ = slice[3]
	}()
	c := panicCrash(fmt.Errorf("saving task %q failed", "Buy milk"), false)
	if c.Message != "" || !strings.Contains(c.Detail, "Buy milk") {
		t.Fatalf("custom error message must stay local: %+v", c)
	}
}

func TestStatsGating(t *testing.T) {
	stats := &fakeStatsSink{}
	m := newManager(t, nil, stats)
	m.Track(TaskCreated)
	m.Flush(context.Background())
	if len(stats.payloads) != 0 {
		t.Fatal("sent while statistics are off")
	}
	if err := m.SetUsageStatistics(true); err != nil {
		t.Fatal(err)
	}
	m.Track("task_title") // not on the allowlist
	m.Flush(context.Background())
	if len(stats.payloads) != 0 {
		t.Fatal("unknown event produced a payload")
	}
	for i := 0; i < 7; i++ {
		m.Track(TaskCreated)
	}
	m.Track(AppLaunched)
	m.Flush(context.Background())
	if len(stats.payloads) != 1 {
		t.Fatalf("payloads %d", len(stats.payloads))
	}
	p := stats.payloads[0]
	if p.Events["task_created"] != "6-20" || p.Events["app_launched"] != "1" || len(p.Events) != 2 {
		t.Fatalf("events %v", p.Events)
	}
	if p.InstallID == "" || p.AppVersion != "1.2.3" || p.OS == "" {
		t.Fatalf("payload %+v", p)
	}
	m.Flush(context.Background())
	if len(stats.payloads) != 1 {
		t.Fatal("counters were not cleared after flushing")
	}
}

func TestStatsNeverCountedWhenUnconfigured(t *testing.T) {
	m := newManager(t, nil, nil)
	if err := m.SetUsageStatistics(true); err != ErrUnavailable {
		t.Fatalf("consent accepted without a sink: %v", err)
	}
	if m.Status().UsageStatistics || m.Status().InstallID != "" {
		t.Fatalf("state changed: %+v", m.Status())
	}
	m.Track(TaskCreated)
	if len(m.counts) != 0 {
		t.Fatal("counted without a sink")
	}
}

func TestDisablingStatisticsDropsCountsAndInstallID(t *testing.T) {
	stats := &fakeStatsSink{}
	m := newManager(t, nil, stats)
	_ = m.SetUsageStatistics(true)
	m.Track(TaskCreated)
	_ = m.SetUsageStatistics(false)
	if m.Status().InstallID != "" || len(m.counts) != 0 {
		t.Fatalf("state kept after opt-out: %+v %v", m.Status(), m.counts)
	}
	m.Close()
	if len(stats.payloads) != 0 {
		t.Fatal("flushed after opt-out")
	}
}

func TestInstallIDResetAndPersistence(t *testing.T) {
	dir := t.TempDir()
	m, _ := New(Options{Dir: dir, StatsSink: &fakeStatsSink{}})
	if m.Status().InstallID != "" {
		t.Fatal("install ID exists before opt-in")
	}
	_ = m.ResetInstallID()
	if m.Status().InstallID != "" {
		t.Fatal("reset created an ID while off")
	}
	_ = m.SetUsageStatistics(true)
	first := m.Status().InstallID
	if len(first) != 32 {
		t.Fatalf("id %q", first)
	}
	_ = m.ResetInstallID()
	second := m.Status().InstallID
	if second == first || len(second) != 32 {
		t.Fatalf("reset did not change ID: %q %q", first, second)
	}
	again, _ := New(Options{Dir: dir, StatsSink: &fakeStatsSink{}})
	if again.Status().InstallID != second || !again.Status().UsageStatistics {
		t.Fatalf("settings not persisted: %+v", again.Status())
	}
}

func TestDefaultsAreOffAndDamagedSettingsDoNotEnable(t *testing.T) {
	dir := t.TempDir()
	if s := (func() Status { m, _ := New(Options{Dir: dir}); return m.Status() })(); s.CrashReporting || s.UsageStatistics {
		t.Fatal("defaults must be off")
	}
	_ = os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{not json"), 0o600)
	m, err := New(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if s := m.Status(); s.CrashReporting || s.UsageStatistics {
		t.Fatal("damaged file enabled reporting")
	}
}

func TestNoticePendingOnlyWhenSinkConfigured(t *testing.T) {
	if newManager(t, nil, nil).Status().NoticePending {
		t.Fatal("notice shown with no remote sink")
	}
	m := newManager(t, &fakeCrashSink{}, nil)
	if !m.Status().NoticePending {
		t.Fatal("notice not pending")
	}
	_ = m.MarkNoticeSeen()
	if m.Status().NoticePending {
		t.Fatal("notice still pending")
	}
}

func TestNilManagerIsSafe(t *testing.T) {
	var m *Manager
	m.Capture(Crash{})
	m.Track(TaskCreated)
	m.Start()
	m.Close()
	_ = m.Status()
	CapturePanic(m, "x")
}

func TestRecoverRecordsAndRepanics(t *testing.T) {
	m := newManager(t, nil, nil)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("fatal Recover swallowed the panic")
			}
		}()
		defer Recover(m, true)
		panic("kaboom")
	}()
	func() {
		defer Recover(m, false) // must swallow
		panic("handled")
	}()
	data, _ := os.ReadFile(filepath.Join(m.LogDir(), "crash.log"))
	if !strings.Contains(string(data), "kaboom") || !strings.Contains(string(data), "fatal=true") || !strings.Contains(string(data), "handled") {
		t.Fatalf("log: %s", data)
	}
}

func TestSentryDSNParsing(t *testing.T) {
	s := NewSentrySink("https://abc123@o1.ingest.example.com/4505")
	if s == nil || s.endpoint != "https://o1.ingest.example.com/api/4505/envelope/" || s.key != "abc123" {
		t.Fatalf("%+v", s)
	}
	s = NewSentrySink("https://k:secret@host.example/prefix/42")
	if s == nil || s.endpoint != "https://host.example/prefix/api/42/envelope/" || strings.Contains(s.dsn, "secret") {
		t.Fatalf("%+v", s)
	}
	for _, bad := range []string{"", "not a url", "http://k@example.com/1", "https://example.com/1", "https://k@example.com/abc", "ftp://k@h/1"} {
		if NewSentrySink(bad) != nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if NewHTTPStatsSink("") != nil || NewHTTPStatsSink("http://example.com/x") != nil {
		t.Fatal("accepted insecure or empty stats endpoint")
	}
	if NewHTTPStatsSink("https://stats.example/v1") == nil || NewHTTPStatsSink("http://127.0.0.1:1/x") == nil {
		t.Fatal("rejected valid stats endpoint")
	}
}

func TestSentrySinkEnvelope(t *testing.T) {
	var gotPath, gotAuth string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("X-Sentry-Auth")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	sink := NewSentrySink("http://pubkey@" + host + "/7")
	if sink == nil {
		t.Fatal("loopback DSN rejected")
	}
	err := sink.SendCrash(context.Background(), Report{Kind: "panic", Fatal: true, Type: "runtime.Error", Message: "boom", Stack: "s", Time: time.Now(), Version: "1", OS: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/7/envelope/" || !strings.Contains(gotAuth, "sentry_key=pubkey") {
		t.Fatalf("path %q auth %q", gotPath, gotAuth)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 3 {
		t.Fatalf("envelope lines: %d", len(lines))
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &event); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"user", "server_name", "request", "contexts", "breadcrumbs"} {
		if _, ok := event[forbidden]; ok {
			t.Errorf("event contains %q", forbidden)
		}
	}
	if event["level"] != "fatal" || event["release"] != "famo@1" {
		t.Fatalf("event %v", event)
	}
}

func TestStatsSinkPostsOnlyDocumentedFields(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	sink := NewHTTPStatsSink(srv.URL)
	err := sink.SendStats(context.Background(), StatsPayload{InstallID: "i", AppVersion: "v", OS: "darwin", OSVersion: "14", Arch: "arm64", Events: map[string]string{"app_launched": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	for k := range got {
		switch k {
		case "install_id", "app_version", "os", "os_version", "arch", "events":
		default:
			t.Errorf("undocumented field %q", k)
		}
	}
	if len(got) != 6 {
		t.Fatalf("fields %v", got)
	}
}

func TestOpenWithoutBuildConfigHasNoSinks(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := m.Status()
	if s.CrashAvailable || s.StatsAvailable || s.NoticePending {
		t.Fatalf("default build must be sink-free: %+v", s)
	}
}

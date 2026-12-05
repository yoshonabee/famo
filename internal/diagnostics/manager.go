package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const (
	logMaxBytes = 256 << 10
	logKeep     = 3
	maxMessage  = 500
	maxStack    = 8 << 10
	sendTimeout = 3 * time.Second
	flushEvery  = time.Hour
)

// Crash describes one failure before scrubbing.
type Crash struct {
	Kind    string // "panic" or "frontend_error"
	Fatal   bool
	Type    string // error type or name; never user text
	Message string // candidate for remote sinks; scrubbed before sending
	Detail  string // written to the local log only (scrubbed there too)
	Stack   string
}

// Reporter is what the rest of the app depends on. A nil *Manager is a valid
// no-op Reporter.
type Reporter interface {
	// Capture records a crash. It always writes the local log; remote delivery
	// additionally requires consent and a configured sink.
	Capture(Crash)
	// Track counts a usage event. Unknown names, disabled consent, and an
	// unconfigured sink all make it a no-op.
	Track(Event)
}

// Options configures a Manager. Zero sinks mean no remote delivery.
type Options struct {
	Dir       string // holds settings.json and crash.log
	CrashSink CrashSink
	StatsSink StatsSink
	Version   string
	Now       func() time.Time
}

// Status is the state shown in Settings.
type Status struct {
	CrashReporting  bool   `json:"crash_reporting"`
	UsageStatistics bool   `json:"usage_statistics"`
	CrashAvailable  bool   `json:"crash_available"`
	StatsAvailable  bool   `json:"stats_available"`
	NoticePending   bool   `json:"notice_pending"`
	InstallID       string `json:"install_id,omitempty"`
	LogDir          string `json:"log_dir"`
}

type Manager struct {
	opts Options
	log  *RotatingLog
	path string

	mu       sync.Mutex
	settings Settings
	counts   map[Event]int

	wg   sync.WaitGroup
	stop chan struct{}
	once sync.Once
}

// DirFor returns the diagnostics directory for a database file: a sibling named
// after it (famo.db -> famo-diagnostics), so databases that share a directory
// keep separate settings and logs.
func DirFor(dbPath string) string {
	return strings.TrimSuffix(dbPath, filepath.Ext(dbPath)) + "-diagnostics"
}

// Open builds a Manager that uses the build-time sinks from config.go.
func Open(dir string) (*Manager, error) {
	o := Options{Dir: dir, Version: Version}
	if s := NewSentrySink(CrashDSN); s != nil {
		o.CrashSink = s
	}
	if s := NewHTTPStatsSink(StatsEndpoint); s != nil {
		o.StatsSink = s
	}
	return New(o)
}

func New(o Options) (*Manager, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Version == "" {
		o.Version = Version
	}
	path := filepath.Join(o.Dir, "settings.json")
	settings, err := readSettings(path)
	if err != nil {
		// A damaged settings file must not enable anything.
		settings = Settings{}
	}
	m := &Manager{
		opts: o, path: path, settings: settings, counts: map[Event]int{},
		log:  &RotatingLog{Path: filepath.Join(o.Dir, "crash.log"), MaxBytes: logMaxBytes, Keep: logKeep},
		stop: make(chan struct{}),
	}
	return m, nil
}

// Start begins periodic statistics uploads. It is safe to skip when no
// statistics sink is configured.
func (m *Manager) Start() {
	if m == nil || m.opts.StatsSink == nil {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer Recover(m, false)
		t := time.NewTicker(flushEvery)
		defer t.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-t.C:
				m.Flush(context.Background())
			}
		}
	}()
}

// Close stops background work and uploads pending statistics.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.once.Do(func() { close(m.stop) })
	m.wg.Wait()
	m.Flush(context.Background())
}

func (m *Manager) LogDir() string { return m.opts.Dir }

func (m *Manager) Status() Status {
	if m == nil {
		return Status{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{
		CrashReporting: m.settings.CrashReporting, UsageStatistics: m.settings.UsageStatistics,
		CrashAvailable: m.opts.CrashSink != nil, StatsAvailable: m.opts.StatsSink != nil,
		InstallID: m.settings.InstallID, LogDir: m.opts.Dir,
	}
	s.NoticePending = (s.CrashAvailable || s.StatsAvailable) && !m.settings.NoticeSeen
	return s
}

func (m *Manager) update(change func(*Settings)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.settings
	change(&next)
	if err := writeSettings(m.path, next); err != nil {
		return err
	}
	m.settings = next
	if !next.UsageStatistics {
		clear(m.counts)
	}
	return nil
}

// ErrUnavailable is returned when turning on a category whose remote sink was
// not configured at build time.
var ErrUnavailable = errors.New("diagnostics: this build has no remote destination for that category")

func (m *Manager) SetCrashReporting(on bool) error {
	if on && m.opts.CrashSink == nil {
		return ErrUnavailable
	}
	return m.update(func(s *Settings) { s.CrashReporting = on; s.NoticeSeen = true })
}

// SetUsageStatistics turns statistics on or off. The install ID exists only
// while statistics are on: turning them off deletes it.
func (m *Manager) SetUsageStatistics(on bool) error {
	if on && m.opts.StatsSink == nil {
		return ErrUnavailable
	}
	return m.update(func(s *Settings) {
		s.UsageStatistics = on
		s.NoticeSeen = true
		switch {
		case !on:
			s.InstallID = ""
		case s.InstallID == "":
			s.InstallID = newInstallID()
		}
	})
}

// ResetInstallID replaces the random install ID. It is a no-op while
// statistics are off, because no ID exists then.
func (m *Manager) ResetInstallID() error {
	return m.update(func(s *Settings) {
		if s.UsageStatistics {
			s.InstallID = newInstallID()
		}
	})
}

func (m *Manager) MarkNoticeSeen() error {
	return m.update(func(s *Settings) { s.NoticeSeen = true })
}

// Capture implements Reporter.
func (m *Manager) Capture(c Crash) {
	if m == nil {
		return
	}
	now := m.opts.Now()
	m.writeLocal(c, now)
	m.mu.Lock()
	consent := m.settings.CrashReporting
	m.mu.Unlock()
	if !consent || m.opts.CrashSink == nil {
		return
	}
	report := Report{
		Kind: c.Kind, Fatal: c.Fatal, Type: Truncate(ScrubMessage(c.Type), 100),
		Message: Truncate(ScrubMessage(c.Message), maxMessage),
		Stack:   Truncate(ScrubStack(c.Stack), maxStack),
		Time:    now, Version: m.opts.Version, OS: runtime.GOOS, OSVersion: osVersion(), Arch: runtime.GOARCH,
	}
	send := func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_ = m.opts.CrashSink.SendCrash(ctx, report)
	}
	if c.Fatal {
		send() // The process is about to die; deliver before it does.
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() { _ = recover() }()
		send()
	}()
}

func (m *Manager) writeLocal(c Crash, now time.Time) {
	var b strings.Builder
	fmt.Fprintf(&b, "=== %s %s fatal=%t famo %s %s/%s ===\n", now.UTC().Format(time.RFC3339), c.Kind, c.Fatal, m.opts.Version, runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "type: %s\n", ScrubText(c.Type))
	if c.Message != "" {
		fmt.Fprintf(&b, "message: %s\n", Truncate(ScrubText(c.Message), maxMessage))
	}
	if c.Detail != "" {
		fmt.Fprintf(&b, "detail: %s\n", Truncate(ScrubText(c.Detail), maxMessage))
	}
	if c.Stack != "" {
		fmt.Fprintf(&b, "stack:\n%s\n", Truncate(ScrubStack(c.Stack), maxStack))
	}
	b.WriteByte('\n')
	_ = m.log.Write([]byte(b.String()))
}

// Track implements Reporter.
func (m *Manager) Track(e Event) {
	if m == nil || m.opts.StatsSink == nil || !allowed(e) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.UsageStatistics {
		m.counts[e]++
	}
}

// Flush uploads the bucketed counters accumulated since the last flush.
func (m *Manager) Flush(ctx context.Context) {
	if m == nil || m.opts.StatsSink == nil {
		return
	}
	m.mu.Lock()
	if !m.settings.UsageStatistics || len(m.counts) == 0 || m.settings.InstallID == "" {
		m.mu.Unlock()
		return
	}
	payload := StatsPayload{
		InstallID: m.settings.InstallID, AppVersion: m.opts.Version,
		OS: runtime.GOOS, OSVersion: osVersion(), Arch: runtime.GOARCH,
		Events: map[string]string{},
	}
	for e, n := range m.counts {
		payload.Events[string(e)] = Bucket(n)
	}
	clear(m.counts)
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_ = m.opts.StatsSink.SendStats(ctx, payload)
}

// Recover is meant to be deferred at the top of a goroutine or main. It
// records the panic and, when repanic is true, re-raises it so the process
// still terminates exactly as it would have without reporting.
func Recover(r Reporter, repanic bool) {
	v := recover()
	if v == nil {
		return
	}
	if r != nil {
		r.Capture(panicCrash(v, repanic))
	}
	if repanic {
		panic(v)
	}
}

// Go runs fn in a goroutine whose panics are recorded and then re-raised.
func Go(r Reporter, fn func()) {
	go func() {
		defer Recover(r, true)
		fn()
	}()
}

func panicCrash(v any, fatal bool) Crash {
	c := Crash{Kind: "panic", Fatal: fatal, Type: fmt.Sprintf("%T", v), Detail: fmt.Sprint(v), Stack: string(debug.Stack())}
	// Runtime errors (nil dereference, index out of range) carry no user text,
	// so their message may go to a remote sink. Other panic values might.
	if err, ok := v.(runtime.Error); ok {
		c.Message = err.Error()
	}
	return c
}

// CapturePanic records a recovered panic value that the caller handles itself
// (for example an HTTP recoverer that keeps the process alive).
func CapturePanic(r Reporter, v any) {
	if r != nil {
		r.Capture(panicCrash(v, false))
	}
}

// Frontend records an error forwarded from the web UI.
func (m *Manager) Frontend(name, message, stack string) {
	m.Capture(Crash{Kind: "frontend_error", Type: Truncate(name, 100), Message: Truncate(message, maxMessage), Stack: Truncate(stack, maxStack)})
}

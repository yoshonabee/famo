package diagnostics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Report is a scrubbed crash report as handed to a remote sink.
type Report struct {
	Kind      string // "panic" or "frontend_error"
	Fatal     bool
	Type      string
	Message   string
	Stack     string
	Time      time.Time
	Version   string
	OS        string
	OSVersion string
	Arch      string
}

// StatsPayload is the complete body of a usage-statistics upload.
type StatsPayload struct {
	InstallID  string            `json:"install_id"`
	AppVersion string            `json:"app_version"`
	OS         string            `json:"os"`
	OSVersion  string            `json:"os_version,omitempty"`
	Arch       string            `json:"arch"`
	Events     map[string]string `json:"events"`
}

// CrashSink delivers a crash report to a remote service.
type CrashSink interface {
	SendCrash(ctx context.Context, r Report) error
}

// StatsSink delivers usage statistics to a remote service.
type StatsSink interface {
	SendStats(ctx context.Context, p StatsPayload) error
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// validEndpoint accepts https URLs, and plain http only for loopback hosts (so
// tests and local collectors work).
func validEndpoint(u *url.URL) bool {
	if u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "127.0.0.1" || h == "::1" || h == "localhost"
	}
	return false
}

func post(ctx context.Context, client *http.Client, target string, contentType string, header http.Header, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "famo-diagnostics")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("diagnostics endpoint returned %s", resp.Status)
	}
	return nil
}

// HTTPStatsSink posts StatsPayload as JSON to a single endpoint.
type HTTPStatsSink struct {
	endpoint string
	client   *http.Client
}

// NewHTTPStatsSink returns nil when endpoint is empty or not acceptable.
func NewHTTPStatsSink(endpoint string) *HTTPStatsSink {
	u, err := url.Parse(endpoint)
	if endpoint == "" || err != nil || !validEndpoint(u) {
		return nil
	}
	return &HTTPStatsSink{endpoint: u.String(), client: newHTTPClient()}
}

func (s *HTTPStatsSink) SendStats(ctx context.Context, p StatsPayload) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return post(ctx, s.client, s.endpoint, "application/json", nil, body)
}

// SentrySink speaks the small part of the Sentry envelope protocol that a
// crash report needs, so no vendor SDK is linked into Famo. The SDK would add
// a large dependency tree and collect more context (hostname, request data,
// breadcrumbs) than Famo's privacy policy allows.
type SentrySink struct {
	dsn      string
	endpoint string
	key      string
	client   *http.Client
}

// NewSentrySink parses a DSN of the form https://<key>@<host>/<project>.
// It returns nil for an empty or invalid DSN.
func NewSentrySink(dsn string) *SentrySink {
	u, err := url.Parse(dsn)
	if dsn == "" || err != nil || !validEndpoint(u) || u.User == nil || u.User.Username() == "" {
		return nil
	}
	path := strings.Trim(u.Path, "/")
	prefix, project := "", path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		prefix, project = path[:i+1], path[i+1:]
	}
	if _, err := strconv.Atoi(project); err != nil {
		return nil
	}
	endpoint := fmt.Sprintf("%s://%s/%sapi/%s/envelope/", u.Scheme, u.Host, prefix, project)
	public := *u
	public.User = url.User(u.User.Username())
	return &SentrySink{dsn: public.String(), endpoint: endpoint, key: u.User.Username(), client: newHTTPClient()}
}

func (s *SentrySink) SendCrash(ctx context.Context, r Report) error {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	eventID := hex.EncodeToString(id)
	level, platform := "error", "go"
	if r.Fatal {
		level = "fatal"
	}
	if r.Kind == "frontend_error" {
		platform = "javascript"
	}
	event := map[string]any{
		"event_id":  eventID,
		"timestamp": r.Time.UTC().Format(time.RFC3339),
		"platform":  platform,
		"level":     level,
		"release":   "famo@" + r.Version,
		"sdk":       map[string]string{"name": "famo.diagnostics", "version": "1"},
		"exception": map[string]any{"values": []map[string]any{{
			"type": r.Type, "value": r.Message,
			"mechanism": map[string]any{"type": "generic", "handled": !r.Fatal},
		}}},
		"tags":  map[string]string{"kind": r.Kind, "os": r.OS, "os_version": r.OSVersion, "arch": r.Arch},
		"extra": map[string]string{"stack": r.Stack},
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	header, _ := json.Marshal(map[string]string{"event_id": eventID, "dsn": s.dsn, "sent_at": time.Now().UTC().Format(time.RFC3339)})
	itemHeader, _ := json.Marshal(map[string]any{"type": "event", "length": len(payload)})
	var body bytes.Buffer
	body.Write(header)
	body.WriteByte('\n')
	body.Write(itemHeader)
	body.WriteByte('\n')
	body.Write(payload)
	body.WriteByte('\n')
	auth := http.Header{"X-Sentry-Auth": {"Sentry sentry_version=7, sentry_client=famo.diagnostics/1, sentry_key=" + s.key}}
	return post(ctx, s.client, s.endpoint, "application/x-sentry-envelope", auth, body.Bytes())
}

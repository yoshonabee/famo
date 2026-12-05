package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"famo/internal/tasks"
)

func openDB(t *testing.T) *tasks.Store {
	t.Helper()
	db, err := tasks.Open(filepath.Join(t.TempDir(), "famo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := RunIO(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestCLIPairsOnceAndStoresTokenOutsideDiscovery(t *testing.T) {
	db := openDB(t)
	api := newTestAPI(t, db)
	code, _, stderr := runCLI(t, "", "--url", api.url, "today")
	if code != 0 {
		t.Fatalf("today failed: %s", stderr)
	}
	if !strings.Contains(stderr, `"notice"`) || !strings.Contains(stderr, "Approve") {
		t.Fatalf("missing pairing notice: %s", stderr)
	}
	if api.prompts.Load() != 1 || len(api.store.tokens) != 1 {
		t.Fatalf("prompts=%d tokens=%v", api.prompts.Load(), api.store.tokens)
	}
	serverID, _ := db.ServerID(t.Context())
	if _, ok := api.store.tokens[serverID+":famo-agent"]; !ok {
		t.Fatalf("token stored under unexpected account: %v", api.store.tokens)
	}
	if code, _, stderr := runCLI(t, "", "--url", api.url, "today"); code != 0 || api.prompts.Load() != 1 || strings.Contains(stderr, "notice") {
		t.Fatalf("second command paired again: %d %s", code, stderr)
	}
	// A different client name gets its own connection.
	if code, _, _ := runCLI(t, "", "--url", api.url, "--client-name", "Codex", "projects"); code != 0 || api.prompts.Load() != 2 {
		t.Fatalf("client name did not create a separate connection")
	}
	list, _ := db.ListAPITokens(t.Context(), tasks.TokenKindAgent)
	if len(list) != 2 || list[0].Name != "Codex" || list[1].Name != "famo-agent" {
		t.Fatalf("unexpected connections: %+v", list)
	}
}

func TestCLIRepairsAfterRevokeAndReportsDenial(t *testing.T) {
	db := openDB(t)
	api := newTestAPI(t, db)
	if code, _, stderr := runCLI(t, "", "--url", api.url, "add", "--title", "first"); code != 0 {
		t.Fatal(stderr)
	}
	list, _ := db.ListAPITokens(t.Context(), tasks.TokenKindAgent)
	if err := db.RevokeAPIToken(t.Context(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI(t, "", "--url", api.url, "add", "--title", "second"); code != 0 || api.prompts.Load() != 2 {
		t.Fatalf("did not pair again after revoke: %d %s", code, stderr)
	}
	all, _ := db.List(t.Context())
	if len(all) != 2 {
		t.Fatalf("retry duplicated or lost a write: %+v", all)
	}

	api.decision.Store(false)
	list, _ = db.ListAPITokens(t.Context(), tasks.TokenKindAgent)
	for _, token := range list {
		_ = db.RevokeAPIToken(t.Context(), token.ID)
	}
	code, _, stderr := runCLI(t, "", "--url", api.url, "today")
	if code != 1 || !strings.Contains(stderr, "denied") {
		t.Fatalf("denial not reported: %d %s", code, stderr)
	}
	if len(api.store.tokens) != 0 {
		t.Fatalf("stale token kept: %v", api.store.tokens)
	}
}

func TestCLITokenFromEnvironmentAndStdin(t *testing.T) {
	db := openDB(t)
	api := newTestAPI(t, db)
	_, secret, err := db.CreateAPIToken(t.Context(), tasks.TokenKindAgent, "Headless", []string{tasks.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(tokenEnv, secret)
	if code, _, stderr := runCLI(t, "", "--url", api.url, "today"); code != 0 || api.prompts.Load() != 0 {
		t.Fatalf("env token: %d %s", code, stderr)
	}
	code, _, stderr := runCLI(t, "", "--url", api.url, "add", "--title", "x")
	if code != 1 || !strings.Contains(stderr, `"status":403`) || !strings.Contains(stderr, "write") {
		t.Fatalf("missing scope not reported: %d %s", code, stderr)
	}
	t.Setenv(tokenEnv, "famo_revoked")
	if code, _, stderr := runCLI(t, "", "--url", api.url, "today"); code != 1 || !strings.Contains(stderr, tokenEnv) {
		t.Fatalf("invalid env token: %d %s", code, stderr)
	}
	t.Setenv(tokenEnv, "")

	if code, _, stderr := runCLI(t, "famo_wrong\n", "--url", api.url, "pair", "--token-stdin"); code != 1 || !strings.Contains(stderr, `"status":401`) {
		t.Fatalf("bad stdin token: %d %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, secret+"\n", "--url", api.url, "pair", "--token-stdin")
	if code != 0 || !strings.Contains(stdout, `"paired":true`) {
		t.Fatalf("stdin token: %d %s %s", code, stdout, stderr)
	}
	if code, _, _ := runCLI(t, "", "--url", api.url, "today"); code != 0 || api.prompts.Load() != 0 {
		t.Fatal("stored token not used")
	}
	if code, stdout, _ := runCLI(t, "", "--url", api.url, "unpair"); code != 0 || !strings.Contains(stdout, `"removed":true`) || len(api.store.tokens) != 0 {
		t.Fatalf("unpair: %s", stdout)
	}
}

func TestExplicitPairWithScopes(t *testing.T) {
	db := openDB(t)
	api := newTestAPI(t, db)
	code, stdout, stderr := runCLI(t, "", "--url", api.url, "pair", "--scopes", "read")
	if code != 0 {
		t.Fatal(stderr)
	}
	var out struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out.Scopes) != 1 || out.Scopes[0] != "read" {
		t.Fatalf("unexpected pair output: %s", stdout)
	}
	if code, _, stderr := runCLI(t, "", "--url", api.url, "pair", "--scopes", "read,workspace"); code != 1 || !strings.Contains(stderr, "workspace") {
		t.Fatalf("workspace scope must not be pairable: %s", stderr)
	}
}

func TestOlderServerWithoutAuthStillWorks(t *testing.T) {
	db := openDB(t)
	t.Setenv(tokenEnv, "")
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("token sent to a server that doesn't use tokens")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/health":
			w.Write([]byte(`{"status":"ok"}`))
		case "/api/projects":
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(legacy.Close)
	_ = db
	if code, stdout, stderr := runCLI(t, "", "--url", legacy.URL, "projects"); code != 0 || strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("legacy server: %d %s %s", code, stdout, stderr)
	}
}

func TestMCPPairsPerClientApplication(t *testing.T) {
	h := newMCPHarness(t)
	if _, isErr := h.callTool("list_projects", nil); isErr {
		t.Fatal("tool call failed")
	}
	list, _ := h.db.ListAPITokens(t.Context(), tasks.TokenKindAgent)
	if len(list) != 1 || list[0].Name != "test-client (MCP)" {
		t.Fatalf("unexpected MCP connection: %+v", list)
	}
	if err := h.db.RevokeAPIToken(t.Context(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, isErr := h.callTool("list_projects", nil); isErr {
		t.Fatal("tool call after revoke failed")
	}
	if list, _ := h.db.ListAPITokens(t.Context(), tasks.TokenKindAgent); len(list) != 1 || list[0].ID == "" {
		t.Fatalf("did not pair again: %+v", list)
	}
}

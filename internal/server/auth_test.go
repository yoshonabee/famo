package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"famo/internal/tasks"
)

func openStore(t *testing.T) *tasks.Store {
	t.Helper()
	store, err := tasks.Open(filepath.Join(t.TempDir(), "famo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

type requester struct {
	t       *testing.T
	handler http.Handler
}

func (q requester) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	q.t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:8787"+path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	q.handler.ServeHTTP(w, r)
	return w
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func decodeBody[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("invalid JSON %q: %v", w.Body, err)
	}
	return v
}

func newToken(t *testing.T, store *tasks.Store, kind string, scopes ...string) string {
	t.Helper()
	_, secret, err := store.CreateAPIToken(t.Context(), kind, "Client", scopes)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestAuthenticationByMode(t *testing.T) {
	store := openStore(t)
	agentToken := newToken(t, store, tasks.TokenKindAgent, tasks.DefaultAgentScopes...)
	browserToken := newToken(t, store, tasks.TokenKindBrowser)
	browserCookie := map[string]string{"Cookie": SessionCookie + "=" + browserToken}
	agentCookie := map[string]string{"Cookie": SessionCookie + "=" + agentToken}
	web := requester{t, New(store, fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, Options{})}
	desktop := requester{t, NewDesktopAPI(store, nil, Options{})}
	embedded := requester{t, NewEmbedded(store, nil)}

	for _, tc := range []struct {
		name   string
		q      requester
		path   string
		header map[string]string
		status int
		code   string
	}{
		{"web without credentials", web, "/api/tasks", nil, 401, "sign_in_required"},
		{"legacy path without credentials", web, "/tasks", nil, 401, "sign_in_required"},
		{"web with agent token", web, "/api/tasks", bearer(agentToken), 200, ""},
		{"web with browser session", web, "/api/tasks", browserCookie, 200, ""},
		{"web rejects browser session as bearer", web, "/api/tasks", bearer(browserToken), 401, "invalid_token"},
		{"web rejects agent token as cookie", web, "/api/tasks", agentCookie, 401, "sign_in_required"},
		{"web rejects malformed header", web, "/api/tasks", map[string]string{"Authorization": "Basic abc"}, 401, "invalid_token"},
		{"web rejects unknown token", web, "/api/tasks", bearer("famo_unknown"), 401, "invalid_token"},
		{"desktop without credentials", desktop, "/api/tasks", nil, 401, "pairing_required"},
		{"desktop ignores browser sessions", desktop, "/api/tasks", browserCookie, 401, "pairing_required"},
		{"desktop with agent token", desktop, "/tasks", bearer(agentToken), 200, ""},
		{"embedded UI", embedded, "/api/tasks", nil, 200, ""},
		{"health is public", web, "/api/health", nil, 200, ""},
		{"desktop health is public", desktop, "/health", nil, 200, ""},
		{"static assets are public", web, "/", nil, 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.q.do(http.MethodGet, tc.path, "", tc.header)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if tc.code != "" {
				if got := decodeBody[map[string]string](t, w)["code"]; got != tc.code {
					t.Fatalf("code %q, want %q", got, tc.code)
				}
				if w.Header().Get("WWW-Authenticate") == "" {
					t.Fatal("missing WWW-Authenticate")
				}
			}
		})
	}

	health := decodeBody[map[string]string](t, desktop.do(http.MethodGet, "/api/health", "", nil))
	serverID, _ := store.ServerID(t.Context())
	if health["status"] != "ok" || health["auth"] != "bearer" || health["server_id"] != serverID || serverID == "" {
		t.Fatalf("unexpected health: %v", health)
	}
	// Origin checks still run before authentication.
	if w := web.do(http.MethodGet, "/api/tasks", "", map[string]string{"Authorization": "Bearer " + agentToken, "Origin": "https://example.com"}); w.Code != 403 {
		t.Fatalf("foreign origin with token: %d", w.Code)
	}
}

func TestScopeEnforcement(t *testing.T) {
	store := openStore(t)
	task, err := store.Create(t.Context(), tasks.CreateInput{Title: "Task"})
	if err != nil {
		t.Fatal(err)
	}
	q := requester{t, NewDesktopAPI(store, nil, Options{})}
	readOnly := bearer(newToken(t, store, tasks.TokenKindAgent, tasks.ScopeRead))
	writer := bearer(newToken(t, store, tasks.TokenKindAgent, tasks.ScopeRead, tasks.ScopeWrite))
	completer := bearer(newToken(t, store, tasks.TokenKindAgent, tasks.ScopeComplete))
	paired := bearer(newToken(t, store, tasks.TokenKindAgent, tasks.DefaultAgentScopes...))
	workspace := bearer(newToken(t, store, tasks.TokenKindAgent, tasks.ScopeWrite, tasks.ScopeWorkspace))
	actions := "/api/tasks/" + task.ID + "/actions"

	expect := func(header map[string]string, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := q.do(method, path, body, header)
		if w.Code != status {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	expect(readOnly, "GET", "/api/tasks", "", 200)
	expect(readOnly, "GET", "/api/projects", "", 200)
	expect(readOnly, "GET", "/api/boards", "", 200)
	expect(readOnly, "GET", "/api/agent/workspace", "", 200)
	w := expect(readOnly, "POST", "/api/tasks", `{"title":"x"}`, 403)
	if body := decodeBody[map[string]string](t, w); body["code"] != "insufficient_scope" || body["scope"] != "write" {
		t.Fatalf("unexpected scope error: %v", body)
	}
	expect(readOnly, "POST", "/api/projects", `{"name":"P"}`, 403)
	expect(readOnly, "POST", "/api/boards", `{"name":"B","project_ids":[]}`, 403)
	expect(completer, "GET", "/api/tasks", "", 403)
	expect(completer, "POST", actions, `{"op":"update","version":1,"description":"no"}`, 403)
	expect(writer, "POST", actions, `{"op":"complete_task","version":1}`, 403)
	expect(writer, "POST", actions, `{"op":"update","version":1,"description":"notes"}`, 200)
	expect(completer, "POST", actions, `{"op":"complete_task","version":1}`, 409) // version checks still apply
	expect(completer, "POST", actions, `{"op":"complete_task","version":2}`, 200)
	expect(writer, "POST", actions, `{"op":"reopen_task","version":3}`, 200)

	// Workspace settings need their own scope, which pairing never grants.
	dir := t.TempDir()
	expect(paired, "POST", "/api/agent/workspace", `{"dir":"`+dir+`","prompt":"p"}`, 403)
	expect(paired, "POST", "/api/projects", `{"name":"P","workspace_dir":"`+dir+`"}`, 403)
	expect(paired, "POST", "/api/projects", `{"name":"P"}`, 201)
	expect(workspace, "POST", "/api/agent/workspace", `{"dir":"`+dir+`","prompt":"p"}`, 200)
	expect(workspace, "POST", "/api/projects", `{"name":"Q","workspace_prompt":"Read"}`, 201)

	// The web server enforces the same scopes, and app-only endpoints stay app-only.
	web := requester{t, New(store, nil, Options{})}
	for _, path := range []string{"/api/agent/workspace", "/api/tasks/recently-deleted/cleanup", "/api/agent/connections"} {
		method, body := "POST", `{"dir":"","prompt":""}`
		if path == "/api/agent/connections" {
			method, body = "GET", ""
		} else if strings.Contains(path, "cleanup") {
			body = `{"confirm":true}`
		}
		if w := web.do(method, path, body, paired); w.Code != 403 {
			t.Fatalf("%s %s with a paired token: %d", method, path, w.Code)
		}
	}
	session := map[string]string{"Cookie": SessionCookie + "=" + newToken(t, store, tasks.TokenKindBrowser)}
	if w := web.do("POST", "/api/agent/workspace", `{"dir":"","prompt":""}`, session); w.Code != 200 {
		t.Fatalf("browser session can't edit the workspace: %d %s", w.Code, w.Body)
	}
}

func TestConnectionsListAndRevoke(t *testing.T) {
	store := openStore(t)
	token := newToken(t, store, tasks.TokenKindAgent, tasks.ScopeRead)
	agent := bearer(token)
	embedded := requester{t, NewEmbedded(store, nil)}
	desktop := requester{t, NewDesktopAPI(store, nil, Options{})}
	if w := desktop.do("GET", "/api/tasks", "", agent); w.Code != 200 {
		t.Fatalf("token rejected: %d", w.Code)
	}
	if w := desktop.do("GET", "/api/agent/connections", "", agent); w.Code != 404 {
		t.Fatalf("Agent API exposes connections: %d", w.Code)
	}
	list := decodeBody[[]tasks.APIToken](t, embedded.do("GET", "/api/agent/connections", "", nil))
	if len(list) != 1 || list[0].Name != "Client" || list[0].LastUsedAt == nil || len(list[0].Scopes) != 1 {
		t.Fatalf("unexpected connections: %+v", list)
	}
	if w := embedded.do("POST", "/api/agent/connections/"+list[0].ID+"/revoke", `{}`, nil); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := embedded.do("POST", "/api/agent/connections/"+list[0].ID+"/revoke", `{}`, nil); w.Code != 404 {
		t.Fatalf("repeat revoke: %d", w.Code)
	}
	if w := desktop.do("GET", "/api/tasks", "", agent); w.Code != 401 {
		t.Fatalf("revoked token still works: %d", w.Code)
	}
}

func TestPairingFlow(t *testing.T) {
	store := openStore(t)
	prompts := make(chan PairingRequest, 10)
	pairing := NewPairing(store, func(r PairingRequest) { prompts <- r })
	q := requester{t, NewDesktopAPI(store, nil, Options{Pairing: pairing})}
	type started struct {
		PairingID string   `json:"pairing_id"`
		Secret    string   `json:"secret"`
		Scopes    []string `json:"scopes"`
	}
	start := func(body string, status int) started {
		t.Helper()
		w := q.do("POST", "/api/agent/pair", body, nil)
		if w.Code != status {
			t.Fatalf("start pairing: %d, want %d: %s", w.Code, status, w.Body)
		}
		if status != 202 {
			return started{}
		}
		return decodeBody[started](t, w)
	}
	claim := func(s started, secret string) *httptest.ResponseRecorder {
		return q.do("POST", "/api/agent/pair/"+s.PairingID, `{"secret":"`+secret+`"}`, nil)
	}

	first := start(`{"client_name":"Claude Code (MCP)"}`, 202)
	if strings.Join(first.Scopes, ",") != "read,write,complete" {
		t.Fatalf("default scopes: %v", first.Scopes)
	}
	request := <-prompts
	if request.ID != first.PairingID || request.ClientName != "Claude Code (MCP)" {
		t.Fatalf("unexpected prompt: %+v", request)
	}
	if w := claim(first, first.Secret); w.Code != 200 || decodeBody[map[string]any](t, w)["status"] != "pending" {
		t.Fatalf("pending claim: %d %s", w.Code, w.Body)
	}
	if w := claim(first, "wrong"); w.Code != 404 {
		t.Fatalf("claim with wrong secret: %d", w.Code)
	}
	if err := pairing.Decide(first.PairingID, true); err != nil {
		t.Fatal(err)
	}
	w := claim(first, first.Secret)
	result := decodeBody[struct {
		Status     string
		Token      string
		Connection tasks.APIToken
	}](t, w)
	if w.Code != 200 || result.Status != "approved" || !strings.HasPrefix(result.Token, "famo_") || len(result.Token) < 40 {
		t.Fatalf("approved claim: %d %s", w.Code, w.Body)
	}
	if w := claim(first, first.Secret); w.Code != 404 {
		t.Fatalf("token can be claimed twice: %d", w.Code)
	}
	if w := q.do("GET", "/api/tasks", "", bearer(result.Token)); w.Code != 200 {
		t.Fatalf("paired token rejected: %d", w.Code)
	}
	if result.Connection.Name != "Claude Code (MCP)" || result.Connection.Allows(tasks.ScopeWorkspace) {
		t.Fatalf("unexpected connection: %+v", result.Connection)
	}

	denied := start(`{"client_name":"cli","scopes":["read"]}`, 202)
	<-prompts
	if err := pairing.Decide(denied.PairingID, false); err != nil {
		t.Fatal(err)
	}
	if w := claim(denied, denied.Secret); w.Code != 403 || decodeBody[map[string]string](t, w)["code"] != "pairing_denied" {
		t.Fatalf("denied claim: %d %s", w.Code, w.Body)
	}
	if err := pairing.Decide(denied.PairingID, true); err == nil {
		t.Fatal("decided a finished request")
	}

	start(`{"client_name":"x","scopes":["read","workspace"]}`, 403)
	start(`{"client_name":"x","scopes":["admin"]}`, 400)
	start(`{"client_name":""}`, 400)
	start(`{"client_name":"line\nbreak"}`, 400)

	var pending []started
	for range maxPendingPairing {
		pending = append(pending, start(`{"client_name":"spam"}`, 202))
		<-prompts
	}
	start(`{"client_name":"spam"}`, 429)
	// Requests expire.
	now := time.Now()
	pairing.now = func() time.Time { return now.Add(pairingTTL + time.Second) }
	if w := claim(pending[0], pending[0].Secret); w.Code != 404 {
		t.Fatalf("expired claim: %d", w.Code)
	}
	if err := pairing.Decide(pending[1].PairingID, true); err == nil {
		t.Fatal("approved an expired request")
	}
	start(`{"client_name":"after expiry"}`, 202)

	// Without an approver, pairing explains how to create a token.
	web := requester{t, New(store, nil, Options{})}
	if w := web.do("POST", "/api/agent/pair", `{"client_name":"x"}`, nil); w.Code != 503 || !strings.Contains(w.Body.String(), "famo token create") {
		t.Fatalf("pairing without approver: %d %s", w.Code, w.Body)
	}
	if w := (requester{t, NewEmbedded(store, nil)}).do("POST", "/api/agent/pair", `{"client_name":"x"}`, nil); w.Code != 404 {
		t.Fatalf("embedded handler exposes pairing: %d", w.Code)
	}
}

func TestBrowserSignIn(t *testing.T) {
	store := openStore(t)
	q := requester{t, New(store, fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, Options{SignInCode: "launch-code"})}
	for _, path := range []string{"/api/session", "/api/session?code=wrong", "/api/session?code=launch-cod"} {
		if w := q.do("GET", path, "", nil); w.Code != 403 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	w := q.do("GET", "/api/session?code=launch-code", "", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("sign-in: %d %v", w.Code, w.Header())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge != 90*24*60*60 {
		t.Fatalf("unexpected cookie: %+v", cookies)
	}
	session := map[string]string{"Cookie": SessionCookie + "=" + cookies[0].Value}
	if w := q.do("GET", "/api/agent/connections", "", session); w.Code != 200 {
		t.Fatalf("signed-in browser: %d", w.Code)
	}
	if w := q.do("GET", "/api/session?code=launch-code", "", session); w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 0 {
		t.Fatal("signed-in browser received another session")
	}
	list, _ := store.ListAPITokens(t.Context(), tasks.TokenKindBrowser)
	if len(list) != 1 || list[0].Name != browserClientName {
		t.Fatalf("unexpected browser sessions: %+v", list)
	}
	// Without a configured code, sign-in is unavailable.
	if w := (requester{t, New(store, nil, Options{})}).do("GET", "/api/session?code=", "", nil); w.Code != 403 {
		t.Fatalf("empty code: %d", w.Code)
	}
}

func TestAgentWritesAreAttributed(t *testing.T) {
	store := openStore(t)
	_, secret, err := store.CreateAPIToken(t.Context(), tasks.TokenKindAgent, "Claude Code (MCP)", tasks.DefaultAgentScopes)
	if err != nil {
		t.Fatal(err)
	}
	agent := requester{t, asAgentHeader(NewDesktopAPI(store, nil, Options{}), secret)}
	ui := requester{t, NewEmbedded(store, nil)}
	type view struct {
		tasks.Task
		AgentWrite *tasks.AgentWrite `json:"agent_write"`
	}
	created := decodeBody[view](t, agent.do("POST", "/api/tasks", `{"title":"From agent"}`, nil))
	if created.AgentWrite == nil || created.AgentWrite.ClientName != "Claude Code (MCP)" || created.AgentWrite.Op != "create" {
		t.Fatalf("create not attributed: %+v", created)
	}
	updated := decodeBody[view](t, agent.do("POST", "/api/tasks/"+created.ID+"/actions", `{"op":"update","version":1,"description":"notes"}`, nil))
	if updated.AgentWrite == nil || updated.AgentWrite.Op != "update" || updated.Version != 2 {
		t.Fatalf("update not attributed: %+v", updated)
	}
	list := decodeBody[[]view](t, ui.do("GET", "/api/tasks", "", nil))
	if len(list) != 1 || list[0].AgentWrite == nil {
		t.Fatalf("list not attributed: %+v", list)
	}
	context := decodeBody[struct {
		view
		Workspace map[string]string `json:"workspace"`
	}](t, ui.do("GET", "/api/tasks/"+created.ID+"/context", "", nil))
	if context.AgentWrite == nil || context.Workspace == nil {
		t.Fatalf("context not attributed: %+v", context)
	}
	// A later edit in the app clears the attribution for the new version.
	renamed := decodeBody[view](t, ui.do("POST", "/api/tasks/"+created.ID+"/actions", `{"op":"rename","title":"Renamed","version":2}`, nil))
	if renamed.AgentWrite != nil {
		t.Fatalf("app edit attributed to agent: %+v", renamed)
	}
	if got := decodeBody[view](t, ui.do("GET", "/api/tasks/"+created.ID, "", nil)); got.AgentWrite != nil {
		t.Fatalf("stale attribution: %+v", got)
	}
	// Attribution survives revocation.
	tokens, _ := store.ListAPITokens(t.Context(), tasks.TokenKindAgent)
	if err := store.RevokeAPIToken(t.Context(), tokens[0].ID); err != nil {
		t.Fatal(err)
	}
	writes, err := store.AgentWrites(t.Context(), []tasks.TaskVersion{{ID: created.ID, Version: 2}})
	if err != nil || writes[created.ID].ClientName != "Claude Code (MCP)" {
		t.Fatalf("history lost after revoke: %+v, %v", writes, err)
	}
}

func asAgentHeader(h http.Handler, token string) http.Handler {
	return withCredentials(h, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
}

func TestBrowserSessionsExpireAfterIdle(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	now := time.Now()
	session := func(idle time.Duration) (tasks.APIToken, string) {
		t.Helper()
		token, secret, err := store.CreateAPIToken(ctx, tasks.TokenKindBrowser, browserClientName, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.TouchAPIToken(ctx, token.ID, now.Add(-idle)); err != nil {
			t.Fatal(err)
		}
		return token, secret
	}
	ids := func() map[string]bool {
		list, err := store.ListAPITokens(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, token := range list {
			out[token.ID] = true
		}
		return out
	}
	q := requester{t, New(store, nil, Options{})}
	cookie := func(secret string) map[string]string {
		return map[string]string{"Cookie": SessionCookie + "=" + secret}
	}

	active, activeSecret := session(89 * 24 * time.Hour)
	w := q.do("GET", "/api/tasks", "", cookie(activeSecret))
	if w.Code != 200 {
		t.Fatalf("session used within 90 days was rejected: %d", w.Code)
	}
	// Each recorded use slides both the session and its cookie.
	refreshed := w.Result().Cookies()
	if len(refreshed) != 1 || refreshed[0].Value != activeSecret || refreshed[0].MaxAge != 90*24*60*60 || !refreshed[0].HttpOnly {
		t.Fatalf("cookie not refreshed: %+v", refreshed)
	}
	list, _ := store.ListAPITokens(ctx, tasks.TokenKindBrowser)
	for _, token := range list {
		if token.ID == active.ID && (token.LastUsedAt == nil || time.Since(*token.LastUsedAt) > time.Minute) {
			t.Fatalf("last use not extended: %+v", token)
		}
	}

	expired, expiredSecret := session(91 * 24 * time.Hour)
	w = q.do("GET", "/api/tasks", "", cookie(expiredSecret))
	if w.Code != 401 || decodeBody[map[string]string](t, w)["code"] != "sign_in_required" {
		t.Fatalf("idle session accepted: %d %s", w.Code, w.Body)
	}
	if ids()[expired.ID] {
		t.Fatal("expired session was not deleted")
	}

	// Listing connections removes sessions that expired without being used again.
	stale, _ := session(100 * 24 * time.Hour)
	agent, agentSecret, err := store.CreateAPIToken(ctx, tasks.TokenKindAgent, "Old agent", tasks.DefaultAgentScopes)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.TouchAPIToken(ctx, agent.ID, now.Add(-200*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	listed := decodeBody[[]tasks.APIToken](t, q.do("GET", "/api/agent/connections", "", cookie(activeSecret)))
	for _, token := range listed {
		if token.ID == stale.ID {
			t.Fatal("expired session listed")
		}
	}
	if current := ids(); current[stale.ID] || !current[active.ID] || !current[agent.ID] {
		t.Fatalf("unexpected tokens after pruning: %v", current)
	}
	// Agent tokens don't expire from inactivity; they last until revoked.
	if w := q.do("GET", "/api/tasks", "", bearer(agentSecret)); w.Code != 200 {
		t.Fatalf("idle agent token rejected: %d", w.Code)
	}
}

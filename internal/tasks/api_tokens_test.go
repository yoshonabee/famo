package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPITokensAreHashedAndRevocable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "famo.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	token, secret, err := store.CreateAPIToken(ctx, TokenKindAgent, "  Claude Code  ", []string{ScopeComplete, ScopeRead, ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	if token.Name != "Claude Code" || strings.Join(token.Scopes, ",") != "read,complete" {
		t.Fatalf("unexpected token: %+v", token)
	}
	// 32 random bytes in unpadded base64url after the prefix.
	if !strings.HasPrefix(secret, "famo_") || len(secret) != len("famo_")+43 {
		t.Fatalf("unexpected token format: %q", secret)
	}
	_, other, err := store.CreateAPIToken(ctx, TokenKindAgent, "Other", DefaultAgentScopes)
	if err != nil || other == secret {
		t.Fatalf("tokens must be unique: %v", err)
	}

	var stored string
	if err := store.db.QueryRowContext(ctx, `SELECT token_hash FROM api_tokens WHERE id=?`, token.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != HashToken(secret) || strings.Contains(stored, secret) || len(stored) != 64 {
		t.Fatalf("token is not stored as a SHA-256 hash: %q", stored)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wal, _ := os.ReadFile(path + "-wal")
	if strings.Contains(string(raw)+string(wal), secret) {
		t.Fatal("plaintext token written to the database")
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	found, err := store.AuthenticateToken(ctx, secret)
	if err != nil || found.ID != token.ID || !found.Allows(ScopeRead) || found.Allows(ScopeWrite) {
		t.Fatalf("authenticate: %+v, %v", found, err)
	}
	for _, bad := range []string{"", "famo_", secret + "x", strings.TrimPrefix(secret, "famo_"), HashToken(secret)} {
		if _, err := store.AuthenticateToken(ctx, bad); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("accepted %q: %v", bad, err)
		}
	}
	if err := store.TouchAPIToken(ctx, token.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListAPITokens(ctx, TokenKindAgent)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	if err := store.RevokeAPIToken(ctx, token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthenticateToken(ctx, secret); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token still authenticates: %v", err)
	}
	if err := store.RevokeAPIToken(ctx, token.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeat revoke: %v", err)
	}
}

func TestAPITokenValidation(t *testing.T) {
	store := openTestStore(t)
	ctx := t.Context()
	for _, tc := range []struct {
		kind, name string
		scopes     []string
	}{
		{TokenKindAgent, "", DefaultAgentScopes},
		{TokenKindAgent, strings.Repeat("x", 81), DefaultAgentScopes},
		{TokenKindAgent, "tab\tname", DefaultAgentScopes},
		{TokenKindAgent, "ok", nil},
		{TokenKindAgent, "ok", []string{"admin"}},
		{"other", "ok", DefaultAgentScopes},
	} {
		if _, _, err := store.CreateAPIToken(ctx, tc.kind, tc.name, tc.scopes); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	browser, _, err := store.CreateAPIToken(ctx, TokenKindBrowser, "Web browser", nil)
	if err != nil || len(browser.Scopes) != len(AllScopes) {
		t.Fatalf("browser session: %+v, %v", browser, err)
	}
	if scopes, err := ParseScopes("complete, read write"); err != nil || strings.Join(scopes, ",") != "read,write,complete" {
		t.Fatalf("parse scopes: %v, %v", scopes, err)
	}
}

func TestLocalAPIMigrationIsAdditive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "famo.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(t.Context(), CreateInput{Title: "Existing"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.ServerID(t.Context())
	if err != nil || len(first) != 32 {
		t.Fatalf("server ID: %q, %v", first, err)
	}
	// Simulate a database from before access tokens.
	if _, err := store.db.Exec(`DROP TABLE api_tokens; DROP TABLE local_api_identity; DROP TABLE agent_task_writes; DROP TRIGGER tasks_remove_agent_writes`); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(t.Context(), task.ID); err != nil || got.Version != 1 {
		t.Fatalf("existing task changed: %+v, %v", got, err)
	}
	second, err := store.ServerID(t.Context())
	if err != nil || second == "" {
		t.Fatalf("server ID after migration: %q, %v", second, err)
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if third, _ := store.ServerID(t.Context()); third != second {
		t.Fatalf("server ID changed on reopen: %q → %q", second, third)
	}
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("schema version %d, %v", version, err)
	}
}

func TestAgentWritesFollowTaskVersions(t *testing.T) {
	store := openTestStore(t)
	ctx := t.Context()
	token, _, err := store.CreateAPIToken(ctx, TokenKindAgent, "CLI", DefaultAgentScopes)
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(ctx, CreateInput{Title: "T"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordAgentWrite(ctx, task.ID, task.Version, token, "create"); err != nil {
		t.Fatal(err)
	}
	writes, err := store.AgentWrites(ctx, []TaskVersion{{ID: task.ID, Version: 1}, {ID: "missing", Version: 1}})
	if err != nil || len(writes) != 1 || writes[task.ID].ClientName != "CLI" || writes[task.ID].TokenID != token.ID {
		t.Fatalf("writes: %+v, %v", writes, err)
	}
	if writes, _ := store.AgentWrites(ctx, []TaskVersion{{ID: task.ID, Version: 2}}); len(writes) != 0 {
		t.Fatalf("attributed a later version: %+v", writes)
	}
	// Deleting the task row removes its write records.
	if _, err := store.db.Exec(`DELETE FROM task_order WHERE task_id=?; DELETE FROM tasks WHERE id=?`, task.ID, task.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM agent_task_writes`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphaned write records: %d, %v", count, err)
	}
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "famo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestDeleteIdleAPITokens(t *testing.T) {
	store := openTestStore(t)
	ctx := t.Context()
	used, _, err := store.CreateAPIToken(ctx, TokenKindBrowser, "Web browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	unused, _, err := store.CreateAPIToken(ctx, TokenKindBrowser, "Web browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	agent, _, err := store.CreateAPIToken(ctx, TokenKindAgent, "CLI", DefaultAgentScopes)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.TouchAPIToken(ctx, used.ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Unused tokens age from creation; used ones from their last use.
	if err := store.DeleteIdleAPITokens(ctx, TokenKindBrowser, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListAPITokens(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	remaining := map[string]bool{}
	for _, token := range list {
		remaining[token.ID] = true
	}
	if !remaining[used.ID] || remaining[unused.ID] || !remaining[agent.ID] {
		t.Fatalf("unexpected tokens: %v", remaining)
	}
}

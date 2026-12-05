package tasks

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Local API clients authenticate with opaque random bearer tokens. Only a
// SHA-256 hash of each token is stored, so the database cannot be used to
// recover a token. The tokens carry 256 bits of entropy, so a fast hash is
// sufficient: there is nothing to brute-force.

const (
	ScopeRead     = "read"
	ScopeWrite    = "write"
	ScopeComplete = "complete"
	// ScopeWorkspace allows changing the folder and instructions agents work
	// with. Pairing never grants it; it must be granted explicitly.
	ScopeWorkspace = "workspace"

	TokenKindAgent   = "agent"
	TokenKindBrowser = "browser"

	tokenPrefix = "famo_"
)

var (
	AllScopes          = []string{ScopeRead, ScopeWrite, ScopeComplete, ScopeWorkspace}
	DefaultAgentScopes = []string{ScopeRead, ScopeWrite, ScopeComplete}
	ErrUnauthorized    = errors.New("invalid or revoked access token")
)

const apiTokenSchema = `
CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK(kind IN ('agent','browser')),
    name TEXT NOT NULL,
    scopes TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    last_used_at TEXT
);
CREATE TABLE IF NOT EXISTS local_api_identity (
    id INTEGER PRIMARY KEY CHECK(id=1),
    server_id TEXT NOT NULL
);
INSERT OR IGNORE INTO local_api_identity(id,server_id) VALUES(1,lower(hex(randomblob(16))));
CREATE TABLE IF NOT EXISTS agent_task_writes (
    task_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    token_id TEXT NOT NULL,
    client_name TEXT NOT NULL,
    op TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (task_id,version)
);
CREATE INDEX IF NOT EXISTS agent_task_writes_token ON agent_task_writes(token_id);
CREATE TRIGGER IF NOT EXISTS tasks_remove_agent_writes AFTER DELETE ON tasks BEGIN
    DELETE FROM agent_task_writes WHERE task_id=OLD.id;
END;
`

type APIToken struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (t APIToken) Allows(scope string) bool { return slices.Contains(t.Scopes, scope) }

// AgentWrite identifies the connection that produced a task version.
type AgentWrite struct {
	TokenID    string    `json:"token_id"`
	ClientName string    `json:"client_name"`
	Op         string    `json:"op"`
	At         time.Time `json:"at"`
}

func HashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newTokenSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// NormalizeClientName validates a display name chosen by a client or user.
func NormalizeClientName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%w: client names must be 1–80 characters on one line", ErrInvalid)
	}
	return name, nil
}

// NormalizeScopes validates, deduplicates, and orders scopes.
func NormalizeScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, fmt.Errorf("%w: choose at least one scope", ErrInvalid)
	}
	var out []string
	for _, scope := range AllScopes {
		if slices.Contains(scopes, scope) {
			out = append(out, scope)
		}
	}
	for _, scope := range scopes {
		if !slices.Contains(AllScopes, scope) {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, scope)
		}
	}
	return out, nil
}

// ParseScopes reads a comma- or space-separated scope list.
func ParseScopes(value string) ([]string, error) {
	return NormalizeScopes(strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }))
}

// CreateAPIToken stores a new token and returns its only plaintext copy.
func (s *Store) CreateAPIToken(ctx context.Context, kind, name string, scopes []string) (APIToken, string, error) {
	if kind != TokenKindAgent && kind != TokenKindBrowser {
		return APIToken{}, "", fmt.Errorf("%w: unknown token kind", ErrInvalid)
	}
	name, err := NormalizeClientName(name)
	if err != nil {
		return APIToken{}, "", err
	}
	if kind == TokenKindBrowser {
		scopes = AllScopes
	}
	scopes, err = NormalizeScopes(scopes)
	if err != nil {
		return APIToken{}, "", err
	}
	token := APIToken{ID: id(), Kind: kind, Name: name, Scopes: scopes, CreatedAt: time.Now().UTC()}
	secret := newTokenSecret()
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens(id,kind,name,scopes,token_hash,created_at) VALUES(?,?,?,?,?,?)`,
		token.ID, token.Kind, token.Name, strings.Join(token.Scopes, " "), HashToken(secret), token.CreatedAt.Format(time.RFC3339Nano),
	); err != nil {
		return APIToken{}, "", err
	}
	return token, secret, nil
}

// AuthenticateToken resolves a plaintext token. It returns ErrUnauthorized for
// malformed, unknown, or revoked tokens.
func (s *Store) AuthenticateToken(ctx context.Context, secret string) (APIToken, error) {
	if !strings.HasPrefix(secret, tokenPrefix) || len(secret) > 128 {
		return APIToken{}, ErrUnauthorized
	}
	token, err := scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE token_hash=?`, HashToken(secret)))
	if errors.Is(err, sql.ErrNoRows) {
		return APIToken{}, ErrUnauthorized
	}
	return token, err
}

const tokenColumns = `id,kind,name,scopes,created_at,last_used_at`

type rowScanner interface{ Scan(...any) error }

func scanToken(row rowScanner) (APIToken, error) {
	var token APIToken
	var scopes, created string
	var lastUsed sql.NullString
	if err := row.Scan(&token.ID, &token.Kind, &token.Name, &scopes, &created, &lastUsed); err != nil {
		return APIToken{}, err
	}
	token.Scopes = strings.Fields(scopes)
	var err error
	if token.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return APIToken{}, err
	}
	if lastUsed.Valid {
		at, err := time.Parse(time.RFC3339Nano, lastUsed.String)
		if err != nil {
			return APIToken{}, err
		}
		token.LastUsedAt = &at
	}
	return token, nil
}

// TouchAPIToken records when a token was last used.
func (s *Store) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at=? WHERE id=?`, at.UTC().Format(time.RFC3339Nano), id)
	return err
}

// ListAPITokens returns tokens of one kind, newest first. An empty kind lists all.
func (s *Store) ListAPITokens(ctx context.Context, kind string) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE ?='' OR kind=? ORDER BY created_at DESC,id`, kind, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		token, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, token)
	}
	return out, rows.Err()
}

// RevokeAPIToken deletes a token so it can no longer authenticate. Recorded
// agent writes keep the connection's name.
func (s *Store) RevokeAPIToken(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w: connection not found", ErrNotFound)
	}
	return nil
}

// DeleteIdleAPITokens deletes tokens of a kind last used, or if never used
// created, before cutoff.
func (s *Store) DeleteIdleAPITokens(ctx context.Context, kind string, cutoff time.Time) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE kind=?`, kind)
	if err != nil {
		return err
	}
	var idle []string
	for rows.Next() {
		token, err := scanToken(rows)
		if err != nil {
			rows.Close()
			return err
		}
		lastActive := token.CreatedAt
		if token.LastUsedAt != nil {
			lastActive = *token.LastUsedAt
		}
		if lastActive.Before(cutoff) {
			idle = append(idle, token.ID)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range idle {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

// ServerID identifies this database to local API clients, so a client can keep
// separate tokens for separate Famo databases. It is not a credential.
func (s *Store) ServerID(ctx context.Context) (string, error) {
	var serverID string
	err := s.db.QueryRowContext(ctx, `SELECT server_id FROM local_api_identity WHERE id=1`).Scan(&serverID)
	return serverID, err
}

// RecordAgentWrite remembers which connection produced a task version.
func (s *Store) RecordAgentWrite(ctx context.Context, taskID string, version int, token APIToken, op string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO agent_task_writes(task_id,version,token_id,client_name,op,created_at)
		VALUES(?,?,?,?,?,?)`,
		taskID, version, token.ID, token.Name, op, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// AgentWrites returns the agent write that produced each task's current
// version. Tasks last changed in the app or by sync are absent.
func (s *Store) AgentWrites(ctx context.Context, versions []TaskVersion) (map[string]AgentWrite, error) {
	out := map[string]AgentWrite{}
	if len(versions) == 0 {
		return out, nil
	}
	data, err := json.Marshal(versions)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.task_id,w.token_id,w.client_name,w.op,w.created_at
		FROM json_each(?) v
		JOIN agent_task_writes w ON w.task_id=json_extract(v.value,'$.id') AND w.version=json_extract(v.value,'$.version')`,
		string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID, at string
		var write AgentWrite
		if err := rows.Scan(&taskID, &write.TokenID, &write.ClientName, &write.Op, &at); err != nil {
			return nil, err
		}
		if write.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		out[taskID] = write
	}
	return out, rows.Err()
}

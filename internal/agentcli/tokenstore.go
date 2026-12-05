package agentcli

import (
	"strings"
	"sync"
)

// tokenStore keeps access tokens outside the API discovery file. On macOS it
// is the login Keychain. Accounts combine the Famo database's server ID with
// the client name, so each client gets its own connection.
type tokenStore interface {
	load(account string) (string, error)
	save(account, token string) error
	remove(account string) error
	describe() string
}

const (
	tokenEnv           = "FAMO_AGENT_TOKEN"
	keychainServiceEnv = "FAMO_AGENT_KEYCHAIN_SERVICE"
	keychainService    = "io.github.yoshonabee.famo.agent"
)

var newTokenStore = platformTokenStore

func tokenAccount(serverID, clientName string) string {
	var b strings.Builder
	for _, r := range clientName {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return serverID + ":" + b.String()
}

// memoryTokenStore is used by tests.
type memoryTokenStore struct {
	mu     sync.Mutex
	tokens map[string]string
}

func (m *memoryTokenStore) load(account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tokens[account], nil
}

func (m *memoryTokenStore) save(account, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens == nil {
		m.tokens = map[string]string{}
	}
	m.tokens[account] = token
	return nil
}

func (m *memoryTokenStore) remove(account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tokens, account)
	return nil
}

func (*memoryTokenStore) describe() string { return "memory" }

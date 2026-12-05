package desktop

import (
	"net/http"
	"testing"

	"famo/internal/tasks"
)

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// agentToken creates an Agent API token with the default pairing scopes.
func agentToken(t *testing.T, b *Backend) string {
	t.Helper()
	_, secret, err := b.store.Load().CreateAPIToken(t.Context(), tasks.TokenKindAgent, "Test agent", tasks.DefaultAgentScopes)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func agentClient(t *testing.T, b *Backend) *http.Client {
	t.Helper()
	return &http.Client{Transport: bearerTransport{agentToken(t, b)}}
}

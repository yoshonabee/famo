package agentcli

import (
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"famo/internal/server"
	"famo/internal/tasks"
)

type testAPI struct {
	url      string
	store    *memoryTokenStore
	prompts  atomic.Int32
	decision atomic.Value // bool; defaults to allow
}

// newTestAPI serves the desktop Agent API with a pairing prompt that answers
// automatically, and keeps client tokens in memory.
func newTestAPI(t *testing.T, db *tasks.Store) *testAPI {
	t.Helper()
	t.Setenv(tokenEnv, "")
	api := &testAPI{store: &memoryTokenStore{}}
	api.decision.Store(true)
	var pairing *server.Pairing
	pairing = server.NewPairing(db, func(request server.PairingRequest) {
		api.prompts.Add(1)
		_ = pairing.Decide(request.ID, api.decision.Load().(bool))
	})
	httpServer := httptest.NewServer(server.NewDesktopAPI(db, nil, server.Options{Pairing: pairing}))
	t.Cleanup(httpServer.Close)
	api.url = httpServer.URL
	previous := newTokenStore
	newTokenStore = func() tokenStore { return api.store }
	t.Cleanup(func() { newTokenStore = previous })
	return api
}

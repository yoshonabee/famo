package server

import (
	"net/http"
	"testing"

	"famo/internal/tasks"
)

// signedIn adds a browser session cookie to requests without credentials.
func signedIn(t *testing.T, store *tasks.Store, h http.Handler) http.Handler {
	t.Helper()
	_, secret, err := store.CreateAPIToken(t.Context(), tasks.TokenKindBrowser, "Test browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	return withCredentials(h, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: SessionCookie, Value: secret}) })
}

// asAgent adds a bearer token with the given scopes to requests without credentials.
func asAgent(t *testing.T, store *tasks.Store, h http.Handler, scopes ...string) http.Handler {
	t.Helper()
	if len(scopes) == 0 {
		scopes = tasks.DefaultAgentScopes
	}
	_, secret, err := store.CreateAPIToken(t.Context(), tasks.TokenKindAgent, "Test agent", scopes)
	if err != nil {
		t.Fatal(err)
	}
	return withCredentials(h, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) })
}

func withCredentials(h http.Handler, add func(*http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == "" {
			add(r)
		}
		h.ServeHTTP(w, r)
	})
}

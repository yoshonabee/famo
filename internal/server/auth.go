package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"famo/internal/tasks"
)

// mode selects how a handler authenticates requests.
type mode int

const (
	// modeWeb serves the browser UI and the local API on one origin. The
	// browser signs in with a per-launch link and keeps a session cookie;
	// other clients present a bearer token.
	modeWeb mode = iota
	// modeDesktopAgent is the desktop app's optional Agent API listener. Only
	// bearer tokens are accepted.
	modeDesktopAgent
	// modeEmbedded runs inside the desktop app's in-process asset server and
	// is never reachable over a network, so its caller is the app's own UI.
	modeEmbedded
)

// Options configures authentication for network handlers.
type Options struct {
	// Pairing lets clients request a token that the user approves. When nil,
	// the pairing endpoint explains how to create a token instead.
	Pairing *Pairing
	// SignInCode is the secret in this launch's browser sign-in link (web mode).
	SignInCode string
}

const (
	SessionCookie = "famo_session"
	// Browser sessions expire after this long without use; each use extends them.
	sessionIdleTimeout = 90 * 24 * time.Hour
	touchInterval      = time.Minute
	browserClientName  = "Web browser"
)

type principal struct {
	ui    bool // the app's own UI: every permission, including connection management
	token tasks.APIToken
}

func (p principal) allows(scope string) bool { return p.ui || p.token.Allows(scope) }

type principalKey struct{}

func principalFrom(r *http.Request) principal {
	p, _ := r.Context().Value(principalKey{}).(principal)
	return p
}

type authenticator struct {
	store      *tasks.Store
	mode       mode
	signInCode string

	now     func() time.Time
	mu      sync.Mutex
	touched map[string]time.Time
}

func newAuthenticator(store *tasks.Store, m mode, opts Options) *authenticator {
	return &authenticator{store: store, mode: m, signInCode: opts.SignInCode, now: time.Now, touched: map[string]time.Time{}}
}

func unauthorized(w http.ResponseWriter, code, message string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="famo"`)
	write(w, http.StatusUnauthorized, map[string]string{"error": message, "code": code})
}

const pairingRequiredMessage = "Famo requires pairing for local API clients. Update famo-agent and run `famo-agent pair`, then approve the request in Famo. " +
	"For the command-line server, create a token with `famo token create`."

const webAuthMessage = "Sign in with the link that famo printed when it started. Agent clients need an access token: " +
	"create one with `famo token create`, then store it with `famo-agent pair --token-stdin` or set FAMO_AGENT_TOKEN."

func (a *authenticator) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.mode == modeEmbedded {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{ui: true})))
			return
		}
		if header := r.Header.Get("Authorization"); header != "" {
			scheme, value, ok := strings.Cut(header, " ")
			if !ok || !strings.EqualFold(scheme, "Bearer") {
				unauthorized(w, "invalid_token", "Use Authorization: Bearer TOKEN")
				return
			}
			token, _, err := a.authenticate(r.Context(), strings.TrimSpace(value), tasks.TokenKindAgent)
			if errors.Is(err, tasks.ErrUnauthorized) {
				unauthorized(w, "invalid_token", "This access token is invalid or was revoked. Run `famo-agent pair` to connect again.")
				return
			}
			if err != nil {
				fail(w, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{token: token})))
			return
		}
		if a.mode == modeWeb {
			if cookie, err := r.Cookie(SessionCookie); err == nil {
				_, touched, err := a.authenticate(r.Context(), cookie.Value, tasks.TokenKindBrowser)
				if err == nil {
					if touched {
						setSessionCookie(w, cookie.Value) // slide the cookie's expiry with the session
					}
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{ui: true})))
					return
				}
				if !errors.Is(err, tasks.ErrUnauthorized) {
					fail(w, err)
					return
				}
			}
			unauthorized(w, "sign_in_required", webAuthMessage)
			return
		}
		unauthorized(w, "pairing_required", pairingRequiredMessage)
	})
}

// authenticate resolves a token of the given kind and records its use. It
// reports whether the use was recorded, which happens at most once a minute.
// Browser sessions idle for longer than sessionIdleTimeout are deleted.
func (a *authenticator) authenticate(ctx context.Context, secret, kind string) (tasks.APIToken, bool, error) {
	token, err := a.store.AuthenticateToken(ctx, secret)
	if err != nil {
		return tasks.APIToken{}, false, err
	}
	if token.Kind != kind {
		return tasks.APIToken{}, false, tasks.ErrUnauthorized
	}
	now := a.now()
	if token.Kind == tasks.TokenKindBrowser && sessionExpired(token, now) {
		if err := a.store.RevokeAPIToken(ctx, token.ID); err != nil && !errors.Is(err, tasks.ErrNotFound) {
			return tasks.APIToken{}, false, err
		}
		return tasks.APIToken{}, false, tasks.ErrUnauthorized
	}
	a.mu.Lock()
	stale := now.Sub(a.touched[token.ID]) >= touchInterval
	if stale {
		a.touched[token.ID] = now
	}
	a.mu.Unlock()
	if stale {
		if err := a.store.TouchAPIToken(ctx, token.ID, now); err != nil {
			log.Printf("record token use: %v", err)
			stale = false
		}
	}
	return token, stale, nil
}

func sessionExpired(token tasks.APIToken, now time.Time) bool {
	lastActive := token.CreatedAt
	if token.LastUsedAt != nil {
		lastActive = *token.LastUsedAt
	}
	return now.Sub(lastActive) > sessionIdleTimeout
}

func setSessionCookie(w http.ResponseWriter, secret string) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: secret, Path: "/", MaxAge: int(sessionIdleTimeout.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// pruneIdleSessions deletes browser sessions that expired without use.
func (a *authenticator) pruneIdleSessions(ctx context.Context) error {
	return a.store.DeleteIdleAPITokens(ctx, tasks.TokenKindBrowser, a.now().Add(-sessionIdleTimeout))
}

// signIn exchanges this launch's sign-in code for a long-lived browser session.
func (a *authenticator) signIn(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookie); err == nil {
		if _, _, err := a.authenticate(r.Context(), cookie.Value, tasks.TokenKindBrowser); err == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	code := r.URL.Query().Get("code")
	if a.signInCode == "" || subtle.ConstantTimeCompare([]byte(code), []byte(a.signInCode)) != 1 {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "This sign-in link is invalid or from an earlier launch. Open the link that famo printed when it started.\n此登入連結無效或已過期，請開啟 famo 啟動時顯示的連結。", http.StatusForbidden)
		return
	}
	if err := a.pruneIdleSessions(r.Context()); err != nil {
		fail(w, err)
		return
	}
	_, secret, err := a.store.CreateAPIToken(r.Context(), tasks.TokenKindBrowser, browserClientName, nil)
	if err != nil {
		fail(w, err)
		return
	}
	setSessionCookie(w, secret)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func forbiddenScope(w http.ResponseWriter, scope string) {
	write(w, http.StatusForbidden, map[string]string{
		"error": "This connection does not have the " + scope + " scope", "code": "insufficient_scope", "scope": scope,
	})
}

// require wraps a handler with a scope check.
func require(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !principalFrom(r).allows(scope) {
			forbiddenScope(w, scope)
			return
		}
		next(w, r)
	}
}

// requireUI limits a handler to the app's own interface.
func requireUI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !principalFrom(r).ui {
			write(w, http.StatusForbidden, map[string]string{"error": "Only the Famo app can use this endpoint", "code": "app_only"})
			return
		}
		next(w, r)
	}
}

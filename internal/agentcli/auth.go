package agentcli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const defaultClientName = "famo-agent"

// session describes how a command connects and authenticates.
type session struct {
	directURL  string
	infoPath   string
	clientName string
	store      tokenStore
	// pair lets the client request access when it has no token. The user
	// approves the request in the Famo app.
	pair   bool
	notify func(string)
}

// pairMu serializes pairing so concurrent MCP calls show the user one request.
var pairMu sync.Mutex

var errPairingRequired = errors.New("Famo requires pairing for this client. Run `famo-agent pair`, then approve the request in Famo")

// open connects and attaches a token, pairing first if allowed and needed.
func (s session) open(ctx context.Context) (*client, error) {
	c, err := connect(ctx, s.directURL, s.infoPath)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, c); err != nil {
		c.http.CloseIdleConnections()
		return nil, err
	}
	return c, nil
}

func (s session) account(c *client) string { return tokenAccount(c.serverID, s.clientName) }

func (s session) authorize(ctx context.Context, c *client) error {
	if !c.authRequired {
		return nil
	}
	if token := strings.TrimSpace(os.Getenv(tokenEnv)); token != "" {
		c.token, c.tokenSource = token, "env"
		return nil
	}
	token, err := s.store.load(s.account(c))
	if err != nil {
		return err
	}
	if token != "" {
		c.token, c.tokenSource = token, "store"
		return nil
	}
	if !s.pair {
		return errPairingRequired
	}
	pairMu.Lock()
	defer pairMu.Unlock()
	// Another goroutine may have paired while this one waited.
	if token, err := s.store.load(s.account(c)); err != nil {
		return err
	} else if token != "" {
		c.token, c.tokenSource = token, "store"
		return nil
	}
	result, err := requestPairing(ctx, c, s.clientName, nil, s.notify)
	if err != nil {
		return err
	}
	if err := s.store.save(s.account(c), result.Token); err != nil {
		return err
	}
	c.token, c.tokenSource = result.Token, "store"
	return nil
}

// isRevoked reports whether a request failed because its token is no longer valid.
func isRevoked(err error) bool {
	var response *responseError
	return errors.As(err, &response) && response.Status == 401
}

// withClient runs fn with an authorized client. If a stored token was revoked,
// it forgets the token and, when pairing is allowed, pairs again and retries
// once. A 401 is returned before the API performs a write, so retrying is safe.
func (s session) withClient(ctx context.Context, fn func(*client) (any, error)) (any, error) {
	c, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	result, err := fn(c)
	if !isRevoked(err) || c.tokenSource != "store" {
		if isRevoked(err) && c.tokenSource == "env" {
			return nil, fmt.Errorf("the token in %s is invalid or was revoked", tokenEnv)
		}
		return result, err
	}
	if removeErr := s.store.remove(s.account(c)); removeErr != nil {
		return nil, errors.Join(err, removeErr)
	}
	if !s.pair {
		return nil, fmt.Errorf("access to Famo was revoked. Run `famo-agent pair` to connect again")
	}
	c.token = ""
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	return fn(c)
}

type pairingResult struct {
	Status     string `json:"status"`
	Token      string `json:"token"`
	Connection struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	} `json:"connection"`
}

// requestPairing asks the Famo app for access and waits for the user's answer.
func requestPairing(ctx context.Context, c *client, name string, scopes []string, notify func(string)) (pairingResult, error) {
	started, err := call[struct {
		PairingID  string    `json:"pairing_id"`
		Secret     string    `json:"secret"`
		ExpiresAt  time.Time `json:"expires_at"`
		IntervalMS int       `json:"interval_ms"`
	}](ctx, c, "/agent/pair", map[string]any{"client_name": name, "scopes": scopes})
	if err != nil {
		return pairingResult{}, fmt.Errorf("could not request access to Famo: %w", err)
	}
	if notify != nil {
		notify(fmt.Sprintf("Approve “%s” in Famo to continue. The request expires at %s.", name, started.ExpiresAt.Local().Format(time.Kitchen)))
	}
	interval := time.Duration(started.IntervalMS) * time.Millisecond
	if interval < 200*time.Millisecond {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return pairingResult{}, ctx.Err()
		case <-ticker.C:
		}
		result, err := call[pairingResult](ctx, c, "/agent/pair/"+url.PathEscape(started.PairingID), map[string]string{"secret": started.Secret})
		var response *responseError
		if errors.As(err, &response) && response.Code == "pairing_denied" {
			return pairingResult{}, errors.New("access was denied in Famo")
		}
		if errors.As(err, &response) && response.Status == 404 {
			return pairingResult{}, errors.New("the access request expired before it was approved. Run the command again and approve it in Famo")
		}
		if err != nil {
			return pairingResult{}, err
		}
		if result.Status == "approved" && result.Token != "" {
			return result, nil
		}
	}
}

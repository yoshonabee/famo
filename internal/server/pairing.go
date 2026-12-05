package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"famo/internal/tasks"
	"github.com/go-chi/chi/v5"
)

// PairingRequest is shown to the user, who allows or denies it.
type PairingRequest struct {
	ID         string    `json:"id"`
	ClientName string    `json:"client_name"`
	Scopes     []string  `json:"scopes"`
	ExpiresAt  time.Time `json:"expires_at"`
}

const (
	pairingTTL        = 2 * time.Minute
	maxPendingPairing = 3
	pairingPending    = "pending"
	pairingApproved   = "approved"
	pairingDenied     = "denied"
)

var (
	errPairingBusy    = errors.New("too many pending pairing requests; answer or wait for the open ones")
	errPairingUnknown = errors.New("pairing request not found or expired")
)

type pendingPairing struct {
	request    PairingRequest
	secretHash [32]byte
	state      string
}

// Pairing keeps short-lived pairing requests in memory. A client starts a
// request, the user decides through prompt, and the client claims the token
// with the secret it received when starting. Tokens are created only when an
// approved request is claimed, so no unclaimed token is ever stored.
type Pairing struct {
	store  *tasks.Store
	prompt func(PairingRequest)
	now    func() time.Time

	mu      sync.Mutex
	pending map[string]*pendingPairing
}

// NewPairing returns a pairing flow that calls prompt, on its own goroutine,
// for every new request. prompt must eventually call Decide, or the request
// expires.
func NewPairing(store *tasks.Store, prompt func(PairingRequest)) *Pairing {
	return &Pairing{store: store, prompt: prompt, now: time.Now, pending: map[string]*pendingPairing{}}
}

func (p *Pairing) pruneLocked() {
	now := p.now()
	for id, pending := range p.pending {
		if !now.Before(pending.request.ExpiresAt) {
			delete(p.pending, id)
		}
	}
}

func (p *Pairing) start(name string, scopes []string) (PairingRequest, string, error) {
	name, err := tasks.NormalizeClientName(name)
	if err != nil {
		return PairingRequest{}, "", err
	}
	if len(scopes) == 0 {
		scopes = tasks.DefaultAgentScopes
	}
	scopes, err = tasks.NormalizeScopes(scopes)
	if err != nil {
		return PairingRequest{}, "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	open := 0
	for _, pending := range p.pending {
		if pending.state == pairingPending {
			open++
		}
	}
	if open >= maxPendingPairing {
		return PairingRequest{}, "", errPairingBusy
	}
	secret := rand.Text()
	request := PairingRequest{ID: rand.Text(), ClientName: name, Scopes: scopes, ExpiresAt: p.now().Add(pairingTTL)}
	p.pending[request.ID] = &pendingPairing{request: request, secretHash: sha256.Sum256([]byte(secret)), state: pairingPending}
	go p.prompt(request)
	return request, secret, nil
}

// Decide records the user's answer. Answers for expired requests are ignored.
func (p *Pairing) Decide(id string, allow bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	pending, ok := p.pending[id]
	if !ok || pending.state != pairingPending {
		return errPairingUnknown
	}
	pending.state = pairingDenied
	if allow {
		pending.state = pairingApproved
	}
	return nil
}

type claimResult struct {
	Status  string          `json:"status"`
	Token   string          `json:"token,omitempty"`
	Details *tasks.APIToken `json:"connection,omitempty"`
}

func (p *Pairing) claim(r *http.Request, id, secret string) (claimResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	pending, ok := p.pending[id]
	hash := sha256.Sum256([]byte(secret))
	if !ok || subtle.ConstantTimeCompare(hash[:], pending.secretHash[:]) != 1 {
		return claimResult{}, errPairingUnknown
	}
	switch pending.state {
	case pairingPending:
		return claimResult{Status: pairingPending}, nil
	case pairingDenied:
		delete(p.pending, id)
		return claimResult{Status: pairingDenied}, nil
	}
	token, plaintext, err := p.store.CreateAPIToken(r.Context(), tasks.TokenKindAgent, pending.request.ClientName, pending.request.Scopes)
	if err != nil {
		return claimResult{}, err
	}
	delete(p.pending, id)
	return claimResult{Status: pairingApproved, Token: plaintext, Details: &token}, nil
}

const pairingUnavailableMessage = "Pairing needs the Famo desktop app. For the command-line server, create a token with " +
	"`famo token create -db PATH --name NAME`, then store it with `famo-agent pair --token-stdin` or set FAMO_AGENT_TOKEN."

func pairingRoutes(r chi.Router, p *Pairing) {
	r.Post("/agent/pair", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ClientName string   `json:"client_name"`
			Scopes     []string `json:"scopes"`
		}
		if !decode(w, r, &in) {
			return
		}
		if p == nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": pairingUnavailableMessage, "code": "pairing_unavailable"})
			return
		}
		if slices.Contains(in.Scopes, tasks.ScopeWorkspace) {
			write(w, http.StatusForbidden, map[string]string{
				"error": "The workspace scope cannot be granted by pairing", "code": "scope_not_pairable",
			})
			return
		}
		request, secret, err := p.start(in.ClientName, in.Scopes)
		if errors.Is(err, errPairingBusy) {
			write(w, http.StatusTooManyRequests, map[string]string{"error": err.Error(), "code": "pairing_busy"})
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusAccepted, map[string]any{
			"pairing_id": request.ID, "secret": secret, "client_name": request.ClientName,
			"scopes": request.Scopes, "expires_at": request.ExpiresAt, "interval_ms": 500,
		})
	})
	r.Post("/agent/pair/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Secret string `json:"secret"`
		}
		if !decode(w, r, &in) {
			return
		}
		if p == nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": pairingUnavailableMessage, "code": "pairing_unavailable"})
			return
		}
		result, err := p.claim(r, chi.URLParam(r, "id"), in.Secret)
		if errors.Is(err, errPairingUnknown) {
			write(w, http.StatusNotFound, map[string]string{"error": err.Error(), "code": "pairing_expired"})
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		if result.Status == pairingDenied {
			write(w, http.StatusForbidden, map[string]string{"error": "Access was denied in Famo", "code": "pairing_denied", "status": pairingDenied})
			return
		}
		write(w, http.StatusOK, result)
	})
}

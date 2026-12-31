// Package brokers resolves each user's broker connection. Credentials are
// stored encrypted in the database (sealer) and entered by the user on a
// signed-in TradingFloor page, never in the chat.
package brokers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/sealer"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Client is what a connected account offers (the Capital.com client).
type Client interface {
	Quote(ctx context.Context, epic string) (*capital.Quote, error)
	Candles(ctx context.Context, epic, resolution string, max int) ([]capital.Candle, error)
	Accounts(ctx context.Context) ([]capital.Account, error)
	Positions(ctx context.Context) ([]capital.Position, error)
	CandlesRange(ctx context.Context, epic, resolution string, from, to time.Time) ([]capital.Candle, error)
	Transactions(ctx context.Context, from, to time.Time) ([]capital.Transaction, error)
	Market(ctx context.Context, epic string) (*capital.MarketRules, error)
	Open(ctx context.Context, o capital.OrderRequest) (*capital.Confirmation, error)
	Close(ctx context.Context, dealID string) (*capital.Confirmation, error)
	UpdateLevels(ctx context.Context, dealID string, stop, profit *float64) (*capital.Confirmation, error)
	SetTrailing(ctx context.Context, dealID string, distance float64, profit *float64) (*capital.Confirmation, error)
	Preferences(ctx context.Context) (*capital.Preferences, error)
	Activity(ctx context.Context, from, to time.Time) ([]capital.Activity, error)
}

type Registry struct {
	store      *store.Store
	sealer     *sealer.Sealer
	connectURL string
	baseURL    map[string]string // environment -> API base URL
	newClient  func(base string, c capital.Credentials) Client

	mu      sync.Mutex
	clients map[string]Client // account id -> client (keeps the broker session)

	// Wrap, when set, decorates every client handed out (the main service
	// routes broker writes through the execution service this way).
	Wrap func(userID string, c Client) Client
}

func New(st *store.Store, s *sealer.Sealer, publicURL string) *Registry {
	return &Registry{store: st, sealer: s, connectURL: strings.TrimRight(publicURL, "/") + "/connect",
		baseURL:   map[string]string{"demo": capital.DemoURL, "live": capital.LiveURL},
		newClient: func(base string, c capital.Credentials) Client { return capital.New(base, c) },
		clients:   map[string]Client{}}
}

// NotConnectedError tells the user where to connect their account.
type NotConnectedError struct{ URL string }

func (e *NotConnectedError) Error() string {
	return "no Capital.com account is connected for this user. Ask the user to open " + e.URL +
		" (signed in with their passkey) to connect it. Never ask for API keys or passwords in the chat."
}

type sealedCreds struct {
	APIKey     string `json:"api_key"`
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
}

// For returns the user's broker client.
func (r *Registry) For(ctx context.Context, userID string) (Client, error) {
	acc, err := r.store.DefaultBrokerAccount(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &NotConnectedError{URL: r.connectURL}
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[acc.ID]; ok {
		return r.wrap(userID, c), nil
	}
	plain, err := r.sealer.Open(acc.Sealed, acc.Purpose())
	if err != nil {
		return nil, fmt.Errorf("stored credentials can't be decrypted; reconnect at %s", r.connectURL)
	}
	var sc sealedCreds
	if err := json.Unmarshal(plain, &sc); err != nil {
		return nil, err
	}
	c := r.newClient(r.baseURL[acc.Environment], capital.Credentials{APIKey: sc.APIKey, Identifier: sc.Identifier, Password: sc.Password})
	r.clients[acc.ID] = c
	return r.wrap(userID, c), nil
}

// Streamer is what the live price stream needs from a connected account:
// the session tokens and the WebSocket address.
type Streamer interface {
	StreamSession(ctx context.Context) (cst, sec string, err error)
	RenewStreamSession(ctx context.Context) error
	StreamURL() string
}

// Streamer returns the user's broker client for streaming (the plain client,
// sharing the REST session).
func (r *Registry) Streamer(ctx context.Context, userID string) (Streamer, error) {
	if _, err := r.For(ctx, userID); err != nil {
		return nil, err
	}
	acc, err := r.store.DefaultBrokerAccount(ctx, userID)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	c := r.clients[acc.ID]
	r.mu.Unlock()
	s, ok := c.(Streamer)
	if !ok {
		return nil, errors.New("live prices aren't available for this account")
	}
	return s, nil
}

func (r *Registry) wrap(userID string, c Client) Client {
	if r.Wrap == nil {
		return c
	}
	return r.Wrap(userID, c)
}

// Connect checks the credentials against Capital.com, then stores them
// encrypted as the user's default account.
func (r *Registry) Connect(ctx context.Context, userID, environment string, creds capital.Credentials) ([]capital.Account, error) {
	base, ok := r.baseURL[environment]
	if !ok {
		return nil, errors.New("environment must be demo or live")
	}
	if creds.APIKey == "" || creds.Identifier == "" || creds.Password == "" {
		return nil, errors.New("API key, login email and API key password are all required")
	}
	accounts, err := r.newClient(base, creds).Accounts(ctx)
	if err != nil {
		if errors.Is(err, capital.ErrAuth) {
			return nil, errors.New("Capital.com rejected these credentials; check the API key, email and the key's password, and that the key belongs to the " + environment + " account")
		}
		return nil, fmt.Errorf("couldn't reach Capital.com: %v", err)
	}
	plain, _ := json.Marshal(sealedCreds{APIKey: creds.APIKey, Identifier: creds.Identifier, Password: creds.Password})
	acc := &store.BrokerAccount{ID: store.NewBrokerAccountID(), UserID: userID, Broker: "capital.com", Environment: environment}
	acc.Sealed = r.sealer.Seal(plain, acc.Purpose())
	if len(accounts) > 0 {
		acc.Label = accounts[0].Name
	}
	if err := r.store.SaveBrokerAccount(ctx, acc); err != nil {
		return nil, err
	}
	_ = r.store.Audit(ctx, userID, "user:"+userID, "broker_connected", map[string]string{"environment": environment, "account": acc.ID})
	return accounts, nil
}

// --- the connect page's API (session cookie, same origin) ---

// SessionUser and SameOrigin come from the auth package.
type SessionUser func(*http.Request) (*store.User, error)

func (r *Registry) Routes(mux *http.ServeMux, session SessionUser, sameOrigin func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/broker", func(w http.ResponseWriter, req *http.Request) {
		u, err := session(req)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in with your passkey"})
			return
		}
		acc, err := r.store.DefaultBrokerAccount(req.Context(), u.ID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"connected": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"connected": true, "environment": acc.Environment, "label": acc.Label})
	})
	mux.HandleFunc("POST /api/broker", sameOrigin(func(w http.ResponseWriter, req *http.Request) {
		u, err := session(req)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in with your passkey"})
			return
		}
		var in struct {
			Environment string `json:"environment"`
			APIKey      string `json:"api_key"`
			Identifier  string `json:"identifier"`
			Password    string `json:"password"`
		}
		if json.NewDecoder(req.Body).Decode(&in) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		accounts, err := r.Connect(req.Context(), u.ID, in.Environment, capital.Credentials{
			APIKey: strings.TrimSpace(in.APIKey), Identifier: strings.TrimSpace(in.Identifier), Password: in.Password})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		r.mu.Lock()
		r.clients = map[string]Client{} // drop cached sessions for replaced accounts
		r.mu.Unlock()
		names := make([]string, 0, len(accounts))
		for _, a := range accounts {
			names = append(names, fmt.Sprintf("%s (%s)", a.Name, a.Currency))
		}
		writeJSON(w, http.StatusOK, map[string]any{"connected": true, "environment": in.Environment, "accounts": names})
	}))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

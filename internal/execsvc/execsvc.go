// Package execsvc is the Execution Service boundary (spec §8): the
// tradingbud-execution Cloud Run service is the only component that writes
// to Capital.com. Other services send it execution requests over HTTPS
// (authenticated by Cloud Run IAM with a Google ID token); it runs the
// Executor (idempotency, fresh price and slippage checks, reconciliation)
// with the user's broker connection and returns the result.
package execsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// BrokerSource is the user's direct broker connection (brokers.Registry).
type BrokerSource interface {
	For(ctx context.Context, userID string) (brokers.Client, error)
}

// Response is the execution service's answer.
type Response struct {
	Execution *store.Execution `json:"execution,omitempty"`
	Error     string           `json:"error,omitempty"`
	Duplicate bool             `json:"duplicate,omitempty"`
}

// Handler serves POST /v1/execute.
func Handler(x *auto.Executor, brokers BrokerSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req auto.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.UserID == "" || req.Key == "" {
			writeJSON(w, http.StatusBadRequest, Response{Error: "a user_id, idempotency_key and action are required"})
			return
		}
		b, err := brokers.For(r.Context(), req.UserID)
		if err != nil {
			writeJSON(w, http.StatusOK, Response{Error: err.Error()})
			return
		}
		e, err := x.Execute(r.Context(), b, req)
		resp := Response{Execution: e}
		if err != nil {
			resp.Error = err.Error()
			resp.Duplicate = errors.Is(err, store.ErrDuplicate)
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Client sends requests to the execution service; it implements auto.Remote.
type Client struct {
	URL     string
	HTTP    *http.Client
	TokenFn func(ctx context.Context) (string, error) // Google ID token for URL
}

func NewClient(serviceURL string) *Client {
	c := &Client{URL: strings.TrimRight(serviceURL, "/"), HTTP: &http.Client{Timeout: 90 * time.Second}}
	c.TokenFn = idToken(c.URL)
	return c
}

func (c *Client) Execute(ctx context.Context, r auto.Request) (*store.Execution, error) {
	body, _ := json.Marshal(r)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/execute", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if c.TokenFn != nil {
		tok, err := c.TokenFn(ctx)
		if err != nil {
			return nil, fmt.Errorf("execution service auth: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// The request may or may not have reached the service: the caller
		// must treat this like an unconfirmed broker outcome.
		return nil, fmt.Errorf("%w (execution service: %v)", capital.ErrUnconfirmed, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("execution service: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out Response
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	switch {
	case out.Duplicate:
		return out.Execution, store.ErrDuplicate
	case out.Error != "" && out.Execution != nil && out.Execution.Status == auto.ExecUnknown:
		return out.Execution, fmt.Errorf("%w: %s", capital.ErrUnconfirmed, out.Error)
	case out.Error != "":
		return out.Execution, errors.New(out.Error)
	}
	return out.Execution, nil
}

// idToken fetches a Google ID token for audience from the metadata server.
func idToken(audience string) func(ctx context.Context) (string, error) {
	hc := &http.Client{Timeout: 10 * time.Second}
	var mu sync.Mutex
	var tok string
	var exp time.Time
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if tok != "" && time.Now().Before(exp) {
			return tok, nil
		}
		u := "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity?audience=" +
			url.QueryEscape(audience)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		req.Header.Set("Metadata-Flavor", "Google")
		resp, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode != http.StatusOK || len(b) == 0 {
			return "", fmt.Errorf("metadata identity token: HTTP %d", resp.StatusCode)
		}
		tok, exp = strings.TrimSpace(string(b)), time.Now().Add(50*time.Minute)
		return tok, nil
	}
}

// writes wraps a user's broker connection: reads go to Capital.com directly,
// every write goes to the execution service (manual approved actions and
// user-set rules, authorization CLIENT).
type writes struct {
	brokers.Client
	exec   *Client
	userID string
}

// Wrap returns c with its writes routed through the execution service.
func Wrap(c brokers.Client, exec *Client, userID string) brokers.Client {
	return &writes{Client: c, exec: exec, userID: userID}
}

func (w *writes) do(ctx context.Context, r auto.Request) (*capital.Confirmation, error) {
	r.UserID, r.Authorization, r.Key = w.userID, auto.AuthClient, store.NewID("client")
	e, err := w.exec.Execute(ctx, r)
	var cf *capital.Confirmation
	if e != nil && e.Confirmation != nil {
		b, _ := json.Marshal(e.Confirmation)
		_ = json.Unmarshal(b, &cf)
	}
	if err != nil {
		return cf, err
	}
	if cf == nil && e != nil {
		cf = &capital.Confirmation{DealID: e.DealID, DealStatus: "ACCEPTED", Level: e.ExecutedPrice, Epic: e.Epic}
	}
	return cf, nil
}

func (w *writes) Open(ctx context.Context, o capital.OrderRequest) (*capital.Confirmation, error) {
	return w.do(ctx, auto.Request{Action: auto.ActOpen, Epic: o.Epic, Direction: o.Direction, Size: o.Size, Stop: o.StopLevel,
		Target: o.ProfitLevel})
}

func (w *writes) Close(ctx context.Context, dealID string) (*capital.Confirmation, error) {
	return w.do(ctx, auto.Request{Action: auto.ActClose, DealID: dealID})
}

func (w *writes) UpdateLevels(ctx context.Context, dealID string, stop, profit *float64) (*capital.Confirmation, error) {
	return w.do(ctx, auto.Request{Action: auto.ActProtect, DealID: dealID, Stop: stop, Target: profit})
}

func (w *writes) SetTrailing(ctx context.Context, dealID string, distance float64, profit *float64) (*capital.Confirmation, error) {
	return w.do(ctx, auto.Request{Action: auto.ActTrail, DealID: dealID, TrailDistance: distance, Target: profit})
}

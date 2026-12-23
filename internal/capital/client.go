// Package capital is a small Capital.com REST client: session handling, market
// snapshots, historical prices, accounts and positions. Credentials are passed
// in by the caller (from Secret Manager or a local .env) and never logged.
package capital

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	DemoURL = "https://demo-api-capital.backend-capital.com"
	LiveURL = "https://api-capital.backend-capital.com"
)

type Credentials struct {
	APIKey     string
	Identifier string
	Password   string
}

type Client struct {
	base  string
	creds Credentials
	http  *http.Client

	mu       sync.Mutex
	cst, sec string
	lastCall time.Time
}

func New(baseURL string, creds Credentials) *Client {
	return &Client{base: baseURL, creds: creds, http: &http.Client{Timeout: 30 * time.Second}}
}

// Observe, when set, is told about every call to Capital.com (path without
// ids, HTTP status or 0 on a network error, duration). For metrics and logs.
var Observe func(method, path string, status int, d time.Duration, err error)

func observe(method, path string, status int, start time.Time, err error) {
	if Observe == nil {
		return
	}
	parts := strings.Split(path, "/")
	if len(parts) > 4 {
		parts = parts[:4] // /api/v1/positions/{id} -> /api/v1/positions
	}
	Observe(method, strings.Join(parts, "/"), status, time.Since(start), err)
}

// ErrAuth means Capital.com rejected the credentials.
var ErrAuth = errors.New("capital.com authentication failed")

func (c *Client) login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"identifier": c.creds.Identifier, "password": c.creds.Password})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/session", bytes.NewReader(body))
	req.Header.Set("X-CAP-API-KEY", c.creds.APIKey)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		observe(http.MethodPost, "/api/v1/session", 0, start, err)
		return err
	}
	observe(http.MethodPost, "/api/v1/session", resp.StatusCode, start, nil)
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	cst, sec := resp.Header.Get("CST"), resp.Header.Get("X-SECURITY-TOKEN")
	if resp.StatusCode != http.StatusOK || cst == "" || sec == "" {
		return fmt.Errorf("%w (HTTP %d)", ErrAuth, resp.StatusCode)
	}
	c.cst, c.sec = cst, sec
	return nil
}

// get performs an authenticated GET.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, q, nil, out)
}

// do performs an authenticated request, logging in when needed and once more
// if the session has expired. Calls are spaced to stay under 10 per second.
// A request that changes something is never retried after it reached
// Capital.com, except on 401 (which means it was not processed).
func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if c.cst == "" {
			if err := c.login(ctx); err != nil {
				return err
			}
		}
		if wait := 110*time.Millisecond - time.Since(c.lastCall); wait > 0 {
			time.Sleep(wait)
		}
		u := c.base + path
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, _ := http.NewRequestWithContext(ctx, method, u, rd)
		req.Header.Set("CST", c.cst)
		req.Header.Set("X-SECURITY-TOKEN", c.sec)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		resp, err := c.http.Do(req)
		c.lastCall = time.Now()
		if err != nil {
			observe(method, path, 0, start, err)
			return err
		}
		observe(method, path, resp.StatusCode, start, nil)
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.cst = "" // session expired: log in again and retry once
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return &APIError{Path: path, Status: resp.StatusCode, Code: apiError(data)}
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(data, out)
	}
	return ErrAuth
}

// APIError is a non-200 answer from Capital.com.
type APIError struct {
	Path   string
	Status int
	Code   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("capital.com %s: HTTP %d: %s", e.Path, e.Status, e.Code)
}

func apiError(body []byte) string {
	var e struct {
		ErrorCode string `json:"errorCode"`
	}
	if json.Unmarshal(body, &e) == nil && e.ErrorCode != "" {
		return e.ErrorCode
	}
	if len(body) > 200 {
		body = body[:200]
	}
	return string(body)
}

// Quote is a market snapshot.
type Quote struct {
	Epic          string  `json:"epic"`
	Name          string  `json:"name"`
	Currency      string  `json:"currency"`
	Bid           float64 `json:"bid"`
	Offer         float64 `json:"offer"`
	High          float64 `json:"high"`
	Low           float64 `json:"low"`
	ChangePct     float64 `json:"change_pct"`
	MarketStatus  string  `json:"market_status"`
	UpdateTimeUTC string  `json:"update_time_utc"`
}

func (c *Client) Quote(ctx context.Context, epic string) (*Quote, error) {
	var r struct {
		Instrument struct {
			Epic, Name, Currency string
		} `json:"instrument"`
		Snapshot struct {
			MarketStatus     string  `json:"marketStatus"`
			PercentageChange float64 `json:"percentageChange"`
			UpdateTimeUTC    string  `json:"updateTimeUTC"` // updateTime is local time
			Bid              float64 `json:"bid"`
			Offer            float64 `json:"offer"`
			High             float64 `json:"high"`
			Low              float64 `json:"low"`
		} `json:"snapshot"`
	}
	if err := c.get(ctx, "/api/v1/markets/"+url.PathEscape(epic), nil, &r); err != nil {
		return nil, err
	}
	return &Quote{Epic: epic, Name: r.Instrument.Name, Currency: r.Instrument.Currency,
		Bid: r.Snapshot.Bid, Offer: r.Snapshot.Offer, High: r.Snapshot.High, Low: r.Snapshot.Low,
		ChangePct: r.Snapshot.PercentageChange, MarketStatus: r.Snapshot.MarketStatus,
		UpdateTimeUTC: r.Snapshot.UpdateTimeUTC}, nil
}

// Candle is a mid-price OHLC bar; Time is the bar's open time in UTC.
type Candle struct {
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume float64   `json:"volume"`
}

var Resolutions = map[string]time.Duration{
	"MINUTE": time.Minute, "MINUTE_5": 5 * time.Minute, "MINUTE_15": 15 * time.Minute,
	"MINUTE_30": 30 * time.Minute, "HOUR": time.Hour, "HOUR_4": 4 * time.Hour,
	"DAY": 24 * time.Hour, "WEEK": 7 * 24 * time.Hour,
}

// Candles returns up to max bars ending now (Capital.com allows up to 1000).
func (c *Client) Candles(ctx context.Context, epic, resolution string, max int) ([]Candle, error) {
	if _, ok := Resolutions[resolution]; !ok {
		return nil, fmt.Errorf("unknown resolution %q", resolution)
	}
	if max <= 0 || max > 1000 {
		max = 1000
	}
	type side struct{ Bid, Ask float64 }
	var r struct {
		Prices []struct {
			SnapshotTimeUTC  string  `json:"snapshotTimeUTC"`
			OpenPrice        side    `json:"openPrice"`
			HighPrice        side    `json:"highPrice"`
			LowPrice         side    `json:"lowPrice"`
			ClosePrice       side    `json:"closePrice"`
			LastTradedVolume float64 `json:"lastTradedVolume"`
		} `json:"prices"`
	}
	q := url.Values{"resolution": {resolution}, "max": {fmt.Sprint(max)}}
	if err := c.get(ctx, "/api/v1/prices/"+url.PathEscape(epic), q, &r); err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(r.Prices))
	for _, p := range r.Prices {
		t, err := time.Parse("2006-01-02T15:04:05", p.SnapshotTimeUTC)
		if err != nil {
			continue
		}
		mid := func(s side) float64 { return (s.Bid + s.Ask) / 2 }
		out = append(out, Candle{Time: t.UTC(), Open: mid(p.OpenPrice), High: mid(p.HighPrice),
			Low: mid(p.LowPrice), Close: mid(p.ClosePrice), Volume: p.LastTradedVolume})
	}
	return out, nil
}

type Account struct {
	ID         string  `json:"account_id"`
	Name       string  `json:"name"`
	Currency   string  `json:"currency"`
	Preferred  bool    `json:"preferred"`
	Balance    float64 `json:"balance"`
	Deposit    float64 `json:"deposit"`
	ProfitLoss float64 `json:"profit_loss"`
	Available  float64 `json:"available"`
}

func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var r struct {
		Accounts []struct {
			AccountID   string `json:"accountId"`
			AccountName string `json:"accountName"`
			Preferred   bool   `json:"preferred"`
			Currency    string `json:"currency"`
			Balance     struct {
				Balance, Deposit, ProfitLoss, Available float64
			} `json:"balance"`
		} `json:"accounts"`
	}
	if err := c.get(ctx, "/api/v1/accounts", nil, &r); err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(r.Accounts))
	for _, a := range r.Accounts {
		out = append(out, Account{ID: a.AccountID, Name: a.AccountName, Currency: a.Currency, Preferred: a.Preferred,
			Balance: a.Balance.Balance, Deposit: a.Balance.Deposit, ProfitLoss: a.Balance.ProfitLoss, Available: a.Balance.Available})
	}
	return out, nil
}

type Position struct {
	DealID      string   `json:"deal_id"`
	Epic        string   `json:"epic"`
	Instrument  string   `json:"instrument"`
	Direction   string   `json:"direction"`
	Size        float64  `json:"size"`
	Level       float64  `json:"entry_level"`
	StopLevel   *float64 `json:"stop_level,omitempty"`
	Trailing    bool     `json:"trailing_stop,omitempty"`
	TrailDist   *float64 `json:"trailing_distance,omitempty"`
	ProfitLevel *float64 `json:"profit_level,omitempty"`
	UPL         float64  `json:"unrealized_pnl"`          // in the account's currency (not the instrument's)
	PnLCurrency string   `json:"unrealized_pnl_currency"` // set by the caller from the account
	Currency    string   `json:"instrument_currency"`     // currency the instrument is priced in
	Bid         float64  `json:"bid"`
	Offer       float64  `json:"offer"`
	OpenedUTC   string   `json:"opened_utc"`
}

func (c *Client) Positions(ctx context.Context) ([]Position, error) {
	var r struct {
		Positions []struct {
			Position struct {
				DealID         string   `json:"dealId"`
				Direction      string   `json:"direction"`
				Size           float64  `json:"size"`
				Level          float64  `json:"level"`
				StopLevel      *float64 `json:"stopLevel"`
				TrailingStop   bool     `json:"trailingStop"`
				StopDistance   *float64 `json:"stopDistance"`
				ProfitLevel    *float64 `json:"profitLevel"`
				UPL            float64  `json:"upl"`
				Currency       string   `json:"currency"`
				CreatedDateUTC string   `json:"createdDateUTC"`
			} `json:"position"`
			Market struct {
				Epic           string  `json:"epic"`
				InstrumentName string  `json:"instrumentName"`
				Bid            float64 `json:"bid"`
				Offer          float64 `json:"offer"`
			} `json:"market"`
		} `json:"positions"`
	}
	if err := c.get(ctx, "/api/v1/positions", nil, &r); err != nil {
		return nil, err
	}
	out := make([]Position, 0, len(r.Positions))
	for _, p := range r.Positions {
		out = append(out, Position{DealID: p.Position.DealID, Epic: p.Market.Epic, Instrument: p.Market.InstrumentName,
			Direction: p.Position.Direction, Size: p.Position.Size, Level: p.Position.Level,
			StopLevel: p.Position.StopLevel, Trailing: p.Position.TrailingStop, TrailDist: p.Position.StopDistance,
			ProfitLevel: p.Position.ProfitLevel, UPL: p.Position.UPL,
			Currency: p.Position.Currency, Bid: p.Market.Bid, Offer: p.Market.Offer, OpenedUTC: p.Position.CreatedDateUTC})
	}
	return out, nil
}

// CandlesRange returns bars between from and to (UTC), paging past the
// 1,000-bar limit per request. Oldest first, no duplicates.
func (c *Client) CandlesRange(ctx context.Context, epic, resolution string, from, to time.Time) ([]Candle, error) {
	step, ok := Resolutions[resolution]
	if !ok {
		return nil, fmt.Errorf("unknown resolution %q", resolution)
	}
	type side struct{ Bid, Ask float64 }
	var out []Candle
	seen := map[time.Time]bool{}
	for start := from.UTC(); start.Before(to); {
		end := start.Add(step * 999)
		if end.After(to) {
			end = to.UTC()
		}
		var r struct {
			Prices []struct {
				SnapshotTimeUTC  string  `json:"snapshotTimeUTC"`
				OpenPrice        side    `json:"openPrice"`
				HighPrice        side    `json:"highPrice"`
				LowPrice         side    `json:"lowPrice"`
				ClosePrice       side    `json:"closePrice"`
				LastTradedVolume float64 `json:"lastTradedVolume"`
			} `json:"prices"`
		}
		q := url.Values{"resolution": {resolution}, "max": {"1000"},
			"from": {start.Format("2006-01-02T15:04:05")}, "to": {end.Format("2006-01-02T15:04:05")}}
		if err := c.get(ctx, "/api/v1/prices/"+url.PathEscape(epic), q, &r); err != nil {
			return nil, err
		}
		mid := func(s side) float64 { return (s.Bid + s.Ask) / 2 }
		for _, p := range r.Prices {
			t, err := time.Parse("2006-01-02T15:04:05", p.SnapshotTimeUTC)
			if err != nil || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, Candle{Time: t.UTC(), Open: mid(p.OpenPrice), High: mid(p.HighPrice),
				Low: mid(p.LowPrice), Close: mid(p.ClosePrice), Volume: p.LastTradedVolume})
		}
		start = end
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}

// Transaction is one entry of the account's money history. For TRADE entries
// Amount is the realized profit or loss, in the account currency.
type Transaction struct {
	Date       string  `json:"date_utc"`
	Type       string  `json:"type"`
	Instrument string  `json:"instrument,omitempty"`
	DealID     string  `json:"deal_id,omitempty"`
	Amount     float64 `json:"amount"`
	Currency   string  `json:"currency,omitempty"`
	Reference  string  `json:"reference,omitempty"`
	Note       string  `json:"note,omitempty"`
}

// Transactions returns the account history between from and to.
func (c *Client) Transactions(ctx context.Context, from, to time.Time) ([]Transaction, error) {
	var r struct {
		Transactions []map[string]any `json:"transactions"`
	}
	q := url.Values{"from": {from.UTC().Format("2006-01-02T15:04:05")}, "to": {to.UTC().Format("2006-01-02T15:04:05")}}
	if err := c.get(ctx, "/api/v1/history/transactions", q, &r); err != nil {
		return nil, err
	}
	out := make([]Transaction, 0, len(r.Transactions))
	for _, t := range r.Transactions {
		out = append(out, Transaction{
			Date: str(t, "dateUtc", "dateUTC", "date"), Type: str(t, "transactionType", "type"),
			Instrument: str(t, "instrumentName", "epic"), DealID: str(t, "dealId"),
			Amount: num(t, "size", "amount"), Currency: str(t, "currency"),
			Reference: str(t, "reference"), Note: str(t, "note"),
		})
	}
	return out, nil
}

// str and num read the first present key; Capital.com's field names vary
// across endpoints and some numbers arrive as strings.
func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
	}
	return ""
}

func num(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case string:
			var f float64
			if _, err := fmt.Sscan(v, &f); err == nil {
				return f
			}
		}
	}
	return 0
}

// Activity is one entry of the account's activity history: an open, close
// or change of a position, with who started it (Source: USER for the owner's
// own actions on the platform or API, SYSTEM, SL/TP when a stop or target
// closed it, DEALER).
type Activity struct {
	DateUTC   string         `json:"date_utc"`
	Epic      string         `json:"epic"`
	DealID    string         `json:"deal_id"`
	Source    string         `json:"source"`
	Type      string         `json:"type"`
	Status    string         `json:"status"`
	Direction string         `json:"direction,omitempty"`
	Size      float64        `json:"size,omitempty"`
	Level     float64        `json:"level,omitempty"`
	Stop      *float64       `json:"stop_level,omitempty"`
	Profit    *float64       `json:"profit_level,omitempty"`
	Actions   []string       `json:"actions,omitempty"`  // POSITION_OPENED, POSITION_CLOSED, STOP_LOSS_AMENDED...
	Affected  []string       `json:"affected,omitempty"` // the deal ids the actions touched
	Raw       map[string]any `json:"-"`                  // as the broker sent it, for diagnosis
}

// Activity returns the account's activity history between from and to (at
// most a few days per request, as Capital.com limits the range).
func (c *Client) Activity(ctx context.Context, from, to time.Time) ([]Activity, error) {
	var r struct {
		Activities []map[string]any `json:"activities"`
	}
	q := url.Values{"from": {from.UTC().Format("2006-01-02T15:04:05")}, "to": {to.UTC().Format("2006-01-02T15:04:05")},
		"detailed": {"true"}}
	if err := c.get(ctx, "/api/v1/history/activity", q, &r); err != nil {
		return nil, err
	}
	out := make([]Activity, 0, len(r.Activities))
	for _, a := range r.Activities {
		x := Activity{DateUTC: str(a, "dateUTC", "dateUtc", "date"), Epic: str(a, "epic"), DealID: str(a, "dealId"),
			Source: str(a, "source"), Type: str(a, "type"), Status: str(a, "status"), Raw: a}
		// The fields sit at the top level (as TradeLab read them) or, with
		// detailed=true, also under details: read either.
		d, _ := a["details"].(map[string]any)
		pick := func(k string) (any, bool) {
			if v, ok := a[k]; ok && v != nil {
				return v, true
			}
			if v, ok := d[k]; ok && v != nil {
				return v, true
			}
			return nil, false
		}
		if v, ok := pick("direction"); ok {
			x.Direction = fmt.Sprint(v)
		}
		for k, dst := range map[string]*float64{"size": &x.Size, "level": &x.Level} {
			if v, ok := pick(k); ok {
				*dst = num(map[string]any{k: v}, k)
			}
		}
		if v, ok := pick("stopLevel"); ok {
			f := num(map[string]any{"v": v}, "v")
			x.Stop = &f
		}
		if v, ok := pick("profitLevel"); ok {
			f := num(map[string]any{"v": v}, "v")
			x.Profit = &f
		}
		if acts, ok := d["actions"].([]any); ok {
			for _, ai := range acts {
				if am, ok := ai.(map[string]any); ok {
					x.Actions = append(x.Actions, str(am, "actionType"))
					if id := str(am, "affectedDealId"); id != "" {
						x.Affected = append(x.Affected, id)
					}
				}
			}
		}
		out = append(out, x)
	}
	return out, nil
}

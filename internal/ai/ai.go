// Package ai is the model gateway: one way to ask any provider (Vertex
// Gemini, Anthropic, OpenAI) for JSON that matches a schema, with the
// reasoning effort chosen per task, and with tokens, cost and latency
// measured the same way for every call so teams can be compared.
//
// Schemas are plain JSON Schema in strict form (every property required,
// additionalProperties false); all three providers accept that form.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
	"strings"
	"sync"
	"time"
)

// Efforts, from cheapest to deepest. Each provider maps them to its own knob.
const (
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
)

// Route says which model answers a task and how hard it thinks.
type Route struct {
	Provider string `json:"provider"` // google, anthropic, openai
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	// Fallback is tried when this route fails (not for security or budget).
	Fallback *Fallback `json:"fallback,omitempty"`
}

// Fallback is a route's backup model (it has no fallback of its own).
type Fallback struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

func (r Route) String() string { return r.Provider + "/" + r.Model + "@" + r.Effort }

// Request is one structured call.
type Request struct {
	System    string
	Prompt    string
	Schema    map[string]any
	MaxTokens int           // output cap, thinking included; 0 = 8192
	Timeout   time.Duration // 0 = 120 s
	Agent     string        // who is calling (team:role), for the record
	Trace     string        // correlation id (round id)
	// Essential calls (position management) skip budgets: running out of
	// budget suspends discovery and evaluation, never position protection.
	Essential bool
}

// Usage counts tokens; Out includes reasoning tokens (billed as output).
type Usage struct {
	In, CachedIn, Out int
	Reasoning         int // part of Out spent on reasoning, when the provider reports it
}

// Result is a provider's answer plus what it cost.
type Result struct {
	JSON    json.RawMessage
	Usage   Usage
	CostUSD float64
	Latency time.Duration // model inference only
	Route   Route
	// Security screening of this call.
	ArmorInMs, ArmorOutMs int64
	ArmorCostUSD          float64
	Security              string // PASS, MATCH, ERROR, or empty when not screened
	Retries               int
	FallbackUsed          bool
	Primary               *Route // the route that failed when FallbackUsed
	PrimaryError          string
}

// Provider is one model vendor.
type Provider interface {
	Name() string
	Generate(ctx context.Context, model, effort string, req Request) (json.RawMessage, Usage, error)
}

// Price is USD per million tokens.
type Price struct{ In, CachedIn, Out float64 }

// Prices are standard list prices (short context), checked 2026-12-21.
var Prices = map[string]Price{
	"gemini-3.5-flash":  {In: 1.50, CachedIn: 0.15, Out: 9.00},
	"claude-opus-5-5":   {In: 4.00, CachedIn: 0.20, Out: 20.00},
	"claude-sonnet-5-5": {In: 2.00, CachedIn: 0.10, Out: 10.00},
	"claude-haiku-5-5":  {In: 0.10, CachedIn: 0.01, Out: 0.50},
	"gpt-6.3-astra":     {In: 8.00, CachedIn: 0.40, Out: 40.00},
	"gpt-6.2-sol":       {In: 2.00, CachedIn: 0.10, Out: 10.00},
	"gpt-6-luna":        {In: 0.10, CachedIn: 0.01, Out: 0.50},
}

// Cost prices a call. Unknown models cost 0 and are reported by Known.
func Cost(model string, u Usage) float64 {
	p := Prices[model]
	fresh := u.In - u.CachedIn
	if fresh < 0 {
		fresh = 0
	}
	return (float64(fresh)*p.In + float64(u.CachedIn)*p.CachedIn + float64(u.Out)*p.Out) / 1e6
}

// ErrBudget means the provider's monthly budget is spent.
var ErrBudget = errors.New("ai: budget spent")

// ErrNoProvider means the provider is not configured (no key).
var ErrNoProvider = errors.New("ai: provider not configured")

// SpendFunc returns what a provider has spent since a time (from the store).
type SpendFunc func(ctx context.Context, provider string, since time.Time) (float64, error)

// Gateway routes calls and guards the per-provider monthly budget.
type Gateway struct {
	mu           sync.RWMutex
	providers    map[string]Provider
	Budgets      map[string]float64 // USD per calendar month; 0 or missing = no cap
	DailyBudgets map[string]float64 // USD per day (Location's midnight); 0 or missing = no cap
	// RoleBudgets cap one agent role per day across providers, so support
	// work (judges, evaluation, regime, scout) can't starve decisions.
	RoleBudgets map[string]float64
	// Reserve is the fraction of each provider budget that only the
	// DecisionRoles may use (0: none).
	Reserve       float64
	DecisionRoles map[string]bool
	SpendRole     func(ctx context.Context, role string, since time.Time) (float64, error)
	Location      *time.Location
	breakers      map[string]*breaker
	Spend         SpendFunc
	Now           func() time.Time
	// Guard screens inputs and outputs (Model Armor); GuardMode is block
	// (default) or inspect (record only).
	Guard      Screen
	GuardMode  string
	OnSecurity func(ctx context.Context, ev SecurityEvent)
}

func NewGateway(ps ...Provider) *Gateway {
	g := &Gateway{providers: map[string]Provider{}, Budgets: map[string]float64{}, DailyBudgets: map[string]float64{},
		Now: time.Now, breakers: map[string]*breaker{}}
	for _, p := range ps {
		if p != nil {
			g.providers[p.Name()] = p
		}
	}
	return g
}

// SetBudget sets a provider's monthly cap (0 = none).
func (g *Gateway) SetBudget(provider string, usd float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Budgets[provider] = usd
}

// RoleOf is the role in an agent name ("gemini:discovery" -> "discovery").
func RoleOf(agent string) string {
	if i := strings.LastIndex(agent, ":"); i >= 0 {
		return agent[i+1:]
	}
	return agent
}

// SetRoleBudget sets one role's daily cap across providers (0 = none).
// SetReserve keeps the last fraction of each provider budget for the given
// decision roles (0 turns it off).
func (g *Gateway) SetReserve(fraction float64, decisionRoles ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Reserve = fraction
	g.DecisionRoles = map[string]bool{}
	for _, r := range decisionRoles {
		g.DecisionRoles[r] = true
	}
}

func (g *Gateway) SetRoleBudget(role string, usd float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.RoleBudgets == nil {
		g.RoleBudgets = map[string]float64{}
	}
	g.RoleBudgets[role] = usd
}

// SetDailyBudget sets a provider's daily cap (0 = none).
func (g *Gateway) SetDailyBudget(provider string, usd float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.DailyBudgets[provider] = usd
}

// Has reports whether a provider is configured.
func (g *Gateway) Has(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok := g.providers[name]
	return ok
}

// MonthStart is the first instant of the UTC month containing t.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// ErrCircuitOpen means the provider failed repeatedly and is being rested.
var ErrCircuitOpen = errors.New("ai: provider circuit open after repeated failures")

// breaker is a per-provider circuit breaker: after 5 consecutive failures
// the provider is skipped for 2 minutes, then one trial call is let through.
type breaker struct {
	fails     int
	openUntil time.Time
}

const (
	breakerFailures = 5
	breakerRest     = 2 * time.Minute
)

func (g *Gateway) breakerAllows(provider string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.breakers[provider]
	return b == nil || b.fails < breakerFailures || !now.Before(b.openUntil)
}

func (g *Gateway) breakerResult(provider string, ok bool, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.breakers == nil {
		g.breakers = map[string]*breaker{}
	}
	b := g.breakers[provider]
	if b == nil {
		b = &breaker{}
		g.breakers[provider] = b
	}
	if ok {
		b.fails = 0
		return
	}
	b.fails++
	if b.fails >= breakerFailures {
		b.openUntil = now.Add(breakerRest)
	}
}

// transient errors are worth one more try.
func transient(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, k := range []string{"http 429", "http 500", "http 502", "http 503", "http 504", "529", "overloaded", "timeout",
		"deadline exceeded", "connection reset", "eof", "temporarily"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// Call runs one request on a route, with retries on transient errors, the
// provider's circuit breaker, and the route's fallback when the primary
// fails. Security blocks and budgets are never bypassed by a fallback.
func (g *Gateway) Call(ctx context.Context, r Route, req Request) (*Result, error) {
	res, err := g.callOnce(ctx, r, req)
	if err == nil || r.Fallback == nil || errors.Is(err, ErrSecurity) || errors.Is(err, ErrBudget) ||
		errors.Is(err, ErrNoProvider) {
		return res, err
	}
	fr, ferr := g.callOnce(ctx, Route{Provider: r.Fallback.Provider, Model: r.Fallback.Model, Effort: r.Fallback.Effort}, req)
	primary := r
	primary.Fallback = nil
	fr.FallbackUsed, fr.Primary, fr.PrimaryError = true, &primary, clip(err.Error(), 300)
	fr.CostUSD += res.CostUSD
	fr.Retries += res.Retries
	return fr, ferr
}

func (g *Gateway) callOnce(ctx context.Context, r Route, req Request) (res *Result, err error) {
	ctx, span := tracing.Start(ctx, "ai.call", tracing.S("provider", r.Provider), tracing.S("model", r.Model),
		tracing.S("effort", r.Effort), tracing.S("agent", req.Agent), tracing.S("round_id", req.Trace))
	defer func() {
		if res != nil {
			span.SetAttributes(tracing.I("in_tokens", res.Usage.In), tracing.I("out_tokens", res.Usage.Out),
				tracing.I("reasoning_tokens", res.Usage.Reasoning), tracing.F("cost_usd", res.CostUSD),
				tracing.I("retries", res.Retries), tracing.S("security", res.Security))
		}
		tracing.End(span, err)
	}()
	return g.callOnceInner(ctx, r, req)
}

func (g *Gateway) callOnceInner(ctx context.Context, r Route, req Request) (*Result, error) {
	g.mu.RLock()
	p, ok := g.providers[r.Provider]
	g.mu.RUnlock()
	res := &Result{Route: r}
	res.Route.Fallback = nil
	if !ok {
		return res, fmt.Errorf("%w: %s", ErrNoProvider, r.Provider)
	}
	if _, known := Prices[r.Model]; !known {
		return res, fmt.Errorf("ai: no price for model %q; add it to ai.Prices first", r.Model)
	}
	now := g.Now()
	if !req.Essential && g.Spend != nil {
		g.mu.RLock()
		month, day := g.Budgets[r.Provider], g.DailyBudgets[r.Provider]
		g.mu.RUnlock()
		for _, lim := range []struct {
			usd   float64
			since time.Time
			name  string
		}{{month, MonthStart(now), "monthly"}, {day, DayStart(now, g.Location), "daily"}} {
			if lim.usd <= 0 {
				continue
			}
			// Support roles stop earlier, so the last part of the budget is
			// kept for the trading decisions (the decision roles).
			g.mu.RLock()
			reserve, decision := g.Reserve, g.DecisionRoles[RoleOf(req.Agent)]
			g.mu.RUnlock()
			if reserve > 0 && !decision {
				lim.usd *= 1 - reserve
			}
			spent, err := g.Spend(ctx, r.Provider, lim.since)
			if err != nil {
				return res, fmt.Errorf("ai: budget check: %w", err)
			}
			if spent >= lim.usd {
				return res, fmt.Errorf("%w (%s %s: $%.2f of $%.2f)", ErrBudget, r.Provider, lim.name, spent, lim.usd)
			}
		}
	}
	if role := RoleOf(req.Agent); !req.Essential && g.SpendRole != nil && role != "" {
		g.mu.RLock()
		lim := g.RoleBudgets[role]
		g.mu.RUnlock()
		if lim > 0 {
			spent, err := g.SpendRole(ctx, role, DayStart(now, g.Location))
			if err != nil {
				return res, fmt.Errorf("ai: budget check: %w", err)
			}
			if spent >= lim {
				return res, fmt.Errorf("%w (role %s daily: $%.2f of $%.2f)", ErrBudget, role, spent, lim)
			}
		}
	}
	if !g.breakerAllows(r.Provider, now) {
		return res, fmt.Errorf("%w: %s", ErrCircuitOpen, r.Provider)
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = 8192
	}
	if req.Timeout == 0 {
		req.Timeout = 120 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	// The untrusted part of the input is the prompt (snapshot, news, notes);
	// system instructions are ours.
	t0 := time.Now()
	if err := g.screenInto(cctx, res, r, req, "input", req.Prompt); err != nil {
		res.ArmorInMs = time.Since(t0).Milliseconds()
		return res, err
	}
	res.ArmorInMs = time.Since(t0).Milliseconds()
	var raw json.RawMessage
	var err error
	for attempt := 0; ; attempt++ {
		start := time.Now()
		var u Usage
		raw, u, err = p.Generate(cctx, r.Model, r.Effort, req)
		res.Latency = time.Since(start)
		res.Usage.In, res.Usage.CachedIn = res.Usage.In+u.In, res.Usage.CachedIn+u.CachedIn
		res.Usage.Out, res.Usage.Reasoning = res.Usage.Out+u.Out, res.Usage.Reasoning+u.Reasoning
		if err == nil || attempt >= 2 || !transient(err) || cctx.Err() != nil {
			break
		}
		res.Retries++
		select {
		case <-time.After(time.Duration(1+2*attempt) * time.Second):
		case <-cctx.Done():
		}
	}
	res.CostUSD = Cost(r.Model, res.Usage)
	g.breakerResult(r.Provider, err == nil, g.Now())
	if err != nil {
		return res, err
	}
	if !json.Valid(raw) {
		return res, fmt.Errorf("ai: %s answered with invalid JSON", r)
	}
	t1 := time.Now()
	err = g.screenInto(cctx, res, r, req, "output", string(raw))
	res.ArmorOutMs = time.Since(t1).Milliseconds()
	if err != nil {
		return res, err
	}
	res.JSON = raw
	return res, nil
}

// DayStart is local midnight (loc, default UTC) of the day containing t.
func DayStart(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
}

// screenInto screens and folds the verdict and its cost into the result.
func (g *Gateway) screenInto(ctx context.Context, res *Result, r Route, req Request, direction, text string) error {
	if g.Guard == nil {
		return nil
	}
	verdict, err := g.screen(ctx, r, req, direction, text)
	res.ArmorCostUSD += float64(len(text)) / 4 * ArmorPricePerMTok / 1e6
	rank := map[string]int{"": 0, "PASS": 1, "MATCH": 2, "ERROR": 3}
	if rank[verdict] > rank[res.Security] {
		res.Security = verdict
	}
	return err
}

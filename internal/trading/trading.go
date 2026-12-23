// Package trading turns chat requests into actions that wait for the user's
// passkey, checks them against the user's limits (when requested and again
// when approved), executes them at the broker, and evaluates alerts.
package trading

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// ApprovalTTL is how long a request waits for the passkey.
const ApprovalTTL = 5 * time.Minute

type BrokerSource interface {
	For(ctx context.Context, userID string) (brokers.Client, error)
}

// Publisher tells the user's assistant about an update (MCP Events, Claude routine).
type Publisher interface {
	Publish(ctx context.Context, userID string, u events.Update) int
}

type Service struct {
	store     *store.Store
	brokers   BrokerSource
	pub       Publisher
	publicURL string
	log       *slog.Logger
	now       func() time.Time
	monitorMu sync.Mutex
	handlers  map[string]Handler
}

// Handler runs an approved action owned by another package (the autopilot's
// limit overrides). It returns the message reported to the user.
type Handler func(ctx context.Context, userID string, data json.RawMessage) (string, error)

// Handle registers the handler for an approval action (at startup).
func (s *Service) Handle(action string, h Handler) {
	if s.handlers == nil {
		s.handlers = map[string]Handler{}
	}
	s.handlers[action] = h
}

// RequestAction creates a passkey approval for a registered action.
func (s *Service) RequestAction(ctx context.Context, userID, action, title string, summary, warnings []string,
	data any) (*Pending, error) {
	if _, ok := s.handlers[action]; !ok {
		return nil, fmt.Errorf("no handler for %q", action)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return s.request(ctx, userID, action, Payload{Title: title, Summary: summary, Warnings: warnings, Data: raw})
}

func New(st *store.Store, b BrokerSource, pub Publisher, publicURL string, log *slog.Logger) *Service {
	return &Service{store: st, brokers: b, pub: pub, publicURL: strings.TrimRight(publicURL, "/"), log: log, now: time.Now}
}

// Limits are the user's guardrails. Zero disables a limit.
type Limits struct {
	MaxOpenPositions  int     `json:"max_open_positions" jsonschema:"most positions open at once"`
	MaxTradesPerDay   int     `json:"max_trades_per_day" jsonschema:"most trades opened through TradingFloor per UTC day"`
	DailyLossLimitPct float64 `json:"daily_loss_limit_pct" jsonschema:"block new trades after losing this % of the balance today (realized P&L and funding, UTC day)"`
	MaxMarginPct      float64 `json:"max_margin_pct" jsonschema:"largest estimated margin for one trade, as % of available funds"`
	Timezone          string  `json:"timezone" jsonschema:"IANA time zone that defines the trading day for the daily limits, e.g. America/Mexico_City"`
}

var DefaultLimits = Limits{MaxOpenPositions: 3, MaxTradesPerDay: 6, DailyLossLimitPct: 5, MaxMarginPct: 50, Timezone: "UTC"}

func (l Limits) location() *time.Location {
	if l.Timezone != "" {
		if loc, err := time.LoadLocation(l.Timezone); err == nil {
			return loc
		}
	}
	return time.UTC
}

// dayStart is midnight today in the limits' time zone.
func (l Limits) dayStart(now time.Time) time.Time {
	t := now.In(l.location())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func (s *Service) Limits(ctx context.Context, userID string) (Limits, error) {
	l := DefaultLimits
	_, err := s.store.Setting(ctx, userID, "limits", &l)
	return l, err
}

type HaltState struct {
	Halted bool      `json:"halted"`
	Reason string    `json:"reason,omitempty"`
	Since  time.Time `json:"since,omitempty"`
}

func (s *Service) Halt(ctx context.Context, userID string) (HaltState, error) {
	var h HaltState
	_, err := s.store.Setting(ctx, userID, "halt", &h)
	return h, err
}

// HaltTrading stops new trades and changes immediately (it only reduces risk,
// so it needs no approval) and cancels pending requests' effect: they are
// refused at approval time while halted.
func (s *Service) HaltTrading(ctx context.Context, userID, reason string) (HaltState, error) {
	h := HaltState{Halted: true, Reason: reason, Since: s.now().UTC()}
	if err := s.store.PutSetting(ctx, userID, "halt", h); err != nil {
		return h, err
	}
	_ = s.store.Audit(ctx, userID, "user", "trading.halt", map[string]string{"reason": reason})
	return h, nil
}

// Payload is what the approval page shows and what runs once approved.
type Payload struct {
	Title    string   `json:"title"`
	Summary  []string `json:"summary"`
	Warnings []string `json:"warnings,omitempty"`

	Order  *capital.OrderRequest `json:"order,omitempty"`
	DealID string                `json:"deal_id,omitempty"`
	Epic   string                `json:"epic,omitempty"`
	Stop   *float64              `json:"stop_level,omitempty"`   // set_stop; nil with remove_stop
	Profit *float64              `json:"profit_level,omitempty"` // set_take_profit; nil with remove_take_profit
	Pct    *float64              `json:"pct,omitempty"`          // set_auto_take_profit
	Limits *Limits               `json:"limits,omitempty"`
	// Data is a registered handler's input.
	Data json.RawMessage `json:"data,omitempty"`
	// Setting is a protected setting (autopilot mode, risk policy, sizes).
	Setting *SettingChange `json:"setting,omitempty"`
	Target  string         `json:"target_user,omitempty"` // approve_access
	Trail   *float64       `json:"trail_distance,omitempty"`
	// Overrides are the limits the user chose to bypass for this one trade.
	Overrides []string `json:"overrides,omitempty"`
	// Key identifies the same request (what would run, not the live prices
	// in the summary): a repeat while one is pending returns that one.
	Key string `json:"key,omitempty"`
}

func requestKey(action string, p Payload) string {
	b, _ := json.Marshal(struct {
		A      string
		Order  *capital.OrderRequest
		DealID string
		Stop   *float64
		Profit *float64
		Pct    *float64
		Limits *Limits
		Target string
		Trail  *float64
		Over   []string
		Set    *SettingChange
		Data   json.RawMessage
	}{action, p.Order, p.DealID, p.Stop, p.Profit, p.Pct, p.Limits, p.Target, p.Trail, p.Overrides, p.Setting, p.Data})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// SettingChange stores Value under Key once approved.
type SettingChange struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
	Done  string          `json:"done"` // message after it is applied
}

// protectedSettings may be changed through set_setting approvals.
var protectedSettings = map[string]bool{"autopilot_state": true, "autopilot_policy": true}

// RequestSetting asks for the passkey before storing a protected setting.
func (s *Service) RequestSetting(ctx context.Context, userID, title string, summary, warnings []string, key string,
	value any, done string) (*Pending, error) {
	if !protectedSettings[key] {
		return nil, fmt.Errorf("setting %q can't be changed this way", key)
	}
	if err := s.requireOwner(ctx, userID); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return s.request(ctx, userID, "set_setting", Payload{Title: title, Summary: summary, Warnings: warnings,
		Setting: &SettingChange{Key: key, Value: raw, Done: done}})
}

// Pending is returned to the chat after a request is created.
type Pending struct {
	ApprovalID  string    `json:"approval_id"`
	ApprovalURL string    `json:"approval_url"`
	ExpiresAt   time.Time `json:"expires_at"`
	Title       string    `json:"title"`
	Summary     []string  `json:"summary"`
	Warnings    []string  `json:"warnings,omitempty"`
	Next        string    `json:"next_step"`
}

func (s *Service) request(ctx context.Context, userID, action string, p Payload) (*Pending, error) {
	p.Key = requestKey(action, p)
	if pending, err := s.store.PendingApprovals(ctx, userID, action); err == nil {
		for _, a := range pending {
			var prev Payload
			if json.Unmarshal(a.Payload, &prev) == nil && prev.Key == p.Key {
				return &Pending{ApprovalID: a.ID, ApprovalURL: s.publicURL + "/approve/" + a.ID, ExpiresAt: a.ExpiresAt,
					Title: prev.Title, Summary: prev.Summary, Warnings: prev.Warnings,
					Next: "The same request is already waiting for approval (no duplicate was created). Give the user this link."}, nil
			}
		}
	}
	a, err := s.store.CreateApproval(ctx, userID, action, p, ApprovalTTL)
	if err != nil {
		return nil, err
	}
	url := s.publicURL + "/approve/" + a.ID
	out := &Pending{ApprovalID: a.ID, ApprovalURL: url, ExpiresAt: a.ExpiresAt, Title: p.Title, Summary: p.Summary,
		Warnings: p.Warnings,
		Next: "Nothing has happened yet. Give the user the approval link; they approve or reject it with their passkey " +
			"within 5 minutes. Then check the outcome with get_approval."}
	_ = s.store.Audit(ctx, userID, "chat", "approval.request", map[string]string{"id": a.ID, "action": action, "title": p.Title})
	return out, nil
}

func preferred(accts []capital.Account) (capital.Account, error) {
	for _, a := range accts {
		if a.Preferred {
			return a, nil
		}
	}
	if len(accts) > 0 {
		return accts[0], nil
	}
	return capital.Account{}, errors.New("no trading account found")
}

// fx converts 1 unit of from into to, using Capital.com's FX markets.
func fx(ctx context.Context, b brokers.Client, from, to string) (float64, error) {
	from, to = strings.ToUpper(from), strings.ToUpper(to)
	if from == "" || to == "" || from == to {
		return 1, nil
	}
	if q, err := b.Quote(ctx, from+to); err == nil && q.Bid > 0 {
		return (q.Bid + q.Offer) / 2, nil
	}
	if q, err := b.Quote(ctx, to+from); err == nil && q.Bid > 0 {
		return 2 / (q.Bid + q.Offer), nil
	}
	// No direct market (e.g. JPY to MXN): go through the US dollar.
	if from != "USD" && to != "USD" {
		a, err1 := fx(ctx, b, from, "USD")
		c, err2 := fx(ctx, b, "USD", to)
		if err1 == nil && err2 == nil {
			return a * c, nil
		}
	}
	return 0, fmt.Errorf("no exchange rate for %s/%s", from, to)
}

// Violation is a limit a trade would break; the user can override it for
// one trade with their passkey. The kill switch is not a Violation.
type Violation struct {
	Rule string `json:"rule"` // max_open_positions, max_trades_per_day, daily_loss, max_margin
	Text string `json:"text"`
}

func violationsError(vs []Violation) error {
	var parts []string
	for _, v := range vs {
		parts = append(parts, v.Text)
	}
	return fmt.Errorf("limit: %s. To trade anyway, the user can override this for this one trade: call place_trade again "+
		"with override_limits=true only if the user explicitly asks; they approve the override with their passkey",
		strings.Join(parts, "; "))
}

// checkRisk applies the limits that don't depend on the order itself. It
// returns the limits broken (overridable) and errors (kill switch, broker).
func (s *Service) checkRisk(ctx context.Context, userID string, b brokers.Client, l Limits, acct capital.Account) ([]Violation, error) {
	var vs []Violation
	if h, err := s.Halt(ctx, userID); err != nil {
		return nil, err
	} else if h.Halted {
		return nil, fmt.Errorf("trading is halted (%s); use resume_trading first", h.Reason)
	}
	if l.MaxOpenPositions > 0 {
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		if len(ps) >= l.MaxOpenPositions {
			vs = append(vs, Violation{"max_open_positions", fmt.Sprintf("%d positions already open (max %d)", len(ps), l.MaxOpenPositions)})
		}
	}
	day := l.dayStart(s.now())
	tz := l.location().String()
	if l.MaxTradesPerDay > 0 {
		n, err := s.store.TradesOpenedSince(ctx, userID, day)
		if err != nil {
			return nil, err
		}
		if n >= l.MaxTradesPerDay {
			vs = append(vs, Violation{"max_trades_per_day", fmt.Sprintf("%d trades already opened today (%s day; max %d)", n, tz, l.MaxTradesPerDay)})
		}
	}
	if l.DailyLossLimitPct > 0 && acct.Balance > 0 {
		txs, err := b.Transactions(ctx, day.UTC(), s.now().UTC())
		if err != nil {
			return nil, fmt.Errorf("can't check today's losses: %w", err)
		}
		var today, trades, funding float64
		n := 0
		byInst := map[string]float64{}
		for _, t := range txs {
			switch strings.ToUpper(t.Type) {
			case "TRADE":
				today += t.Amount
				trades += t.Amount
				n++
				byInst[t.Instrument] += t.Amount
			case "SWAP":
				today += t.Amount
				funding += t.Amount
			}
		}
		if limit := acct.Balance * l.DailyLossLimitPct / 100; today <= -limit {
			var parts []string
			for k, v := range byInst {
				parts = append(parts, fmt.Sprintf("%s %.2f", k, v))
			}
			sort.Strings(parts)
			vs = append(vs, Violation{"daily_loss", fmt.Sprintf("today's loss %.2f %s (since midnight %s) reached the daily limit "+
				"of %.2f (%.1f%% of balance); it is the whole Capital.com account: %d closed trade(s) %.2f [%s] and overnight "+
				"funding %.2f, including trades placed outside TradingFloor (get_trade_history with days=1 lists them)",
				-today, acct.Currency, tz, limit, l.DailyLossLimitPct, n, trades, strings.Join(parts, ", "), funding)})
		}
	}
	return vs, nil
}

func normDirection(d string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(d)) {
	case "BUY", "LONG":
		return "BUY", nil
	case "SELL", "SHORT":
		return "SELL", nil
	}
	return "", fmt.Errorf("direction must be BUY or SELL, got %q", d)
}

func fmtNum(x float64) string {
	s := fmt.Sprintf("%.5f", x)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}

// RequestTrade checks a market order and creates its approval.
// RequestTrade checks a market order and creates its approval. With
// override, broken limits become warnings that the passkey approves for this
// one trade; without it they refuse the request.
func (s *Service) RequestTrade(ctx context.Context, userID, epic, direction string, size float64, stop, profit *float64, override bool) (*Pending, error) {
	dir, err := normDirection(direction)
	if err != nil {
		return nil, err
	}
	b, err := s.brokers.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	m, err := b.Market(ctx, epic)
	if err != nil {
		return nil, err
	}
	if m.MarketStatus != "TRADEABLE" {
		return nil, fmt.Errorf("%s is not tradeable now (status %s)", epic, m.MarketStatus)
	}
	if size <= 0 || (m.MinDealSize > 0 && size < m.MinDealSize) || (m.MaxDealSize > 0 && size > m.MaxDealSize) {
		return nil, fmt.Errorf("size %s is outside %s's limits (%s to %s)", fmtNum(size), epic, fmtNum(m.MinDealSize), fmtNum(m.MaxDealSize))
	}
	if inc := m.MinSizeIncrement; inc > 0 {
		if k := size / inc; math.Abs(k-math.Round(k)) > 1e-6 {
			return nil, fmt.Errorf("size must be a multiple of %s for %s", fmtNum(inc), epic)
		}
	}
	price, exitSide := m.Offer, m.Bid
	sign := 1.0
	if dir == "SELL" {
		price, exitSide, sign = m.Bid, m.Offer, -1
	}
	if stop != nil && (*stop-exitSide)*sign >= 0 {
		return nil, fmt.Errorf("stop %s is on the wrong side of the price %s for a %s", fmtNum(*stop), fmtNum(exitSide), dir)
	}
	if profit != nil && (*profit-exitSide)*sign <= 0 {
		return nil, fmt.Errorf("take-profit %s is on the wrong side of the price %s for a %s", fmtNum(*profit), fmtNum(exitSide), dir)
	}
	accts, err := b.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	acct, err := preferred(accts)
	if err != nil {
		return nil, err
	}
	l, err := s.Limits(ctx, userID)
	if err != nil {
		return nil, err
	}
	vs, err := s.checkRisk(ctx, userID, b, l, acct)
	if err != nil {
		return nil, err
	}

	p := Payload{Title: fmt.Sprintf("%s %s %s", dir, fmtNum(size), epic),
		Order: &capital.OrderRequest{Epic: epic, Direction: dir, Size: size, StopLevel: stop, ProfitLevel: profit}}
	p.Summary = append(p.Summary, fmt.Sprintf("%s %s %s (%s) at market, about %s %s", dir, fmtNum(size), m.Name, epic, fmtNum(price), m.Currency),
		fmt.Sprintf("Spread now: %s", fmtNum(m.Offer-m.Bid)))
	rate, fxErr := fx(ctx, b, m.Currency, acct.Currency)
	if fxErr != nil {
		p.Warnings = append(p.Warnings, "Margin and risk could not be converted to "+acct.Currency+": "+fxErr.Error())
	}
	prefs, _ := b.Preferences(ctx) // the account's real leverage; falls back to the market default
	if mp := capital.MarginPct(m, prefs); mp > 0 {
		margin := size * price * mp / 100
		line := fmt.Sprintf("Estimated margin: %.2f %s", margin, m.Currency)
		if fxErr == nil {
			marginAcct := margin * rate
			line = fmt.Sprintf("Estimated margin: %.2f %s (available %.2f %s)", marginAcct, acct.Currency, acct.Available, acct.Currency)
			if l.MaxMarginPct > 0 && acct.Available > 0 && marginAcct > acct.Available*l.MaxMarginPct/100 {
				vs = append(vs, Violation{"max_margin", fmt.Sprintf("estimated margin %.2f %s is over %.0f%% of available funds (%.2f %s)",
					marginAcct, acct.Currency, l.MaxMarginPct, acct.Available, acct.Currency)})
			}
		}
		p.Summary = append(p.Summary, line)
	}
	if stop != nil {
		risk := math.Abs(price-*stop) * size
		line := fmt.Sprintf("Stop: %s (loss if hit: about %.2f %s", fmtNum(*stop), risk, m.Currency)
		if fxErr == nil {
			line = fmt.Sprintf("Stop: %s (loss if hit: about %.2f %s", fmtNum(*stop), risk*rate, acct.Currency)
		}
		p.Summary = append(p.Summary, line+", before slippage)")
	} else {
		p.Summary = append(p.Summary, "Stop: none")
	}
	if profit != nil {
		p.Summary = append(p.Summary, "Take-profit: "+fmtNum(*profit))
	}
	if len(vs) > 0 {
		if !override {
			return nil, violationsError(vs)
		}
		p.Title = "OVERRIDE LIMITS: " + p.Title
		for _, v := range vs {
			p.Overrides = append(p.Overrides, v.Rule)
			p.Warnings = append(p.Warnings, "Overrides your limit, for this trade only: "+v.Text)
		}
	}
	return s.request(ctx, userID, "place_trade", p)
}

func findPosition(ps []capital.Position, dealID string) *capital.Position {
	for i := range ps {
		if ps[i].DealID == dealID {
			return &ps[i]
		}
	}
	return nil
}

func (s *Service) position(ctx context.Context, userID, dealID string) (brokers.Client, *capital.Position, error) {
	b, err := s.brokers.For(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	ps, err := b.Positions(ctx)
	if err != nil {
		return nil, nil, err
	}
	p := findPosition(ps, dealID)
	if p == nil {
		return nil, nil, fmt.Errorf("no open position with deal id %s (list_positions shows the ids)", dealID)
	}
	return b, p, nil
}

// money shows an amount in the instrument's currency converted to the
// account's, e.g. "-848.30 MXN (-44.93 USD)"; it falls back to the
// instrument currency when there is no exchange rate.
func money(ctx context.Context, b brokers.Client, amount float64, instCcy string) string {
	accts, err := b.Accounts(ctx)
	if err != nil {
		return fmt.Sprintf("%.2f %s", amount, instCcy)
	}
	acct, err := preferred(accts)
	if err != nil || acct.Currency == "" || strings.EqualFold(acct.Currency, instCcy) {
		return fmt.Sprintf("%.2f %s", amount, instCcy)
	}
	rate, err := fx(ctx, b, instCcy, acct.Currency)
	if err != nil {
		return fmt.Sprintf("%.2f %s", amount, instCcy)
	}
	return fmt.Sprintf("%.2f %s (%.2f %s)", amount*rate, acct.Currency, amount, instCcy)
}

// accountCurrency is the preferred account's currency ("" if unknown).
func accountCurrency(ctx context.Context, b brokers.Client) string {
	if accts, err := b.Accounts(ctx); err == nil {
		if a, err := preferred(accts); err == nil {
			return a.Currency
		}
	}
	return ""
}

func describe(p *capital.Position) string {
	return fmt.Sprintf("%s %s %s from %s", p.Direction, fmtNum(p.Size), p.Epic, fmtNum(p.Level))
}

// RequestClose creates the approval to close a whole position.
func (s *Service) RequestClose(ctx context.Context, userID, dealID string) (*Pending, error) {
	b, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return nil, err
	}
	pl := Payload{Title: "Close " + describe(p), DealID: dealID, Epic: p.Epic,
		Summary: []string{"Close the whole position at market: " + describe(p),
			fmt.Sprintf("Unrealized P&L now: %.2f %s (it will differ at execution)", p.UPL, accountCurrency(ctx, b))}}
	return s.request(ctx, userID, "close_position", pl)
}

// RequestStop creates the approval to set (stop != nil) or remove a stop.
func (s *Service) RequestStop(ctx context.Context, userID, dealID string, stop *float64) (*Pending, error) {
	b, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return nil, err
	}
	pl := Payload{DealID: dealID, Epic: p.Epic, Stop: stop}
	cur := "none"
	if p.StopLevel != nil {
		cur = fmtNum(*p.StopLevel)
	}
	if stop == nil {
		if p.StopLevel == nil {
			return nil, errors.New("this position has no stop")
		}
		pl.Title = "Remove stop on " + describe(p)
		pl.Summary = []string{"Remove the stop (now " + cur + ") on " + describe(p)}
		pl.Warnings = []string{"Without a stop the loss is not capped."}
		return s.request(ctx, userID, "remove_stop", pl)
	}
	exitSide, sign := p.Bid, 1.0
	if p.Direction == "SELL" {
		exitSide, sign = p.Offer, -1
	}
	if (*stop-exitSide)*sign >= 0 {
		return nil, fmt.Errorf("stop %s is on the wrong side of the price %s for a %s position; it would close at once",
			fmtNum(*stop), fmtNum(exitSide), p.Direction)
	}
	pl.Title = fmt.Sprintf("Stop %s on %s", fmtNum(*stop), describe(p))
	pl.Summary = []string{fmt.Sprintf("Set stop at %s (now %s) on %s", fmtNum(*stop), cur, describe(p)),
		fmt.Sprintf("Price now %s; result at the stop vs entry: about %s, before slippage and funding",
			fmtNum(exitSide), money(ctx, b, (*stop-p.Level)*sign*p.Size, p.Currency))}
	return s.request(ctx, userID, "set_stop", pl)
}

// RequestTakeProfit creates the approval to set (level != nil) or remove a
// take-profit on an open position; the stop is kept.
func (s *Service) RequestTakeProfit(ctx context.Context, userID, dealID string, level *float64) (*Pending, error) {
	b, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return nil, err
	}
	pl := Payload{DealID: dealID, Epic: p.Epic, Profit: level}
	cur := "none"
	if p.ProfitLevel != nil {
		cur = fmtNum(*p.ProfitLevel)
	}
	if level == nil {
		if p.ProfitLevel == nil {
			return nil, errors.New("this position has no take-profit")
		}
		pl.Title = "Remove take-profit on " + describe(p)
		pl.Summary = []string{"Remove the take-profit (now " + cur + ") on " + describe(p)}
		return s.request(ctx, userID, "remove_take_profit", pl)
	}
	exitSide, sign := p.Bid, 1.0
	if p.Direction == "SELL" {
		exitSide, sign = p.Offer, -1
	}
	if (*level-exitSide)*sign <= 0 {
		return nil, fmt.Errorf("take-profit %s is not beyond the current price %s for a %s position; to take the profit now, close it",
			fmtNum(*level), fmtNum(exitSide), p.Direction)
	}
	pl.Title = fmt.Sprintf("Take-profit %s on %s", fmtNum(*level), describe(p))
	pl.Summary = []string{fmt.Sprintf("Set take-profit at %s (now %s) on %s", fmtNum(*level), cur, describe(p)),
		fmt.Sprintf("Price now %s; result at the take-profit vs entry: about %s (%+.2f%% price move)",
			fmtNum(exitSide), money(ctx, b, (*level-p.Level)*sign*p.Size, p.Currency), (*level-p.Level)*sign/p.Level*100)}
	return s.request(ctx, userID, "set_take_profit", pl)
}

// TakeProfitLevel resolves a take-profit given as a level or as a % move
// from the position's entry.
func (s *Service) TakeProfitLevel(ctx context.Context, userID, dealID string, level, pct *float64) (float64, error) {
	if (level == nil) == (pct == nil) {
		return 0, errors.New("give either level or pct")
	}
	if level != nil {
		return *level, nil
	}
	if *pct <= 0 {
		return 0, errors.New("pct must be positive")
	}
	b, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return 0, err
	}
	sign := 1.0
	if p.Direction == "SELL" {
		sign = -1
	}
	decimals := 5
	if m, err := b.Market(ctx, p.Epic); err == nil && m.Decimals > 0 {
		decimals = m.Decimals
	}
	return roundTo(p.Level*(1+sign**pct/100), decimals), nil
}

// AutoTakeProfit is the standing take-profit rule; Pct 0 means off.
type AutoTakeProfit struct {
	Pct float64 `json:"pct"`
}

func (s *Service) AutoTP(ctx context.Context, userID string) (AutoTakeProfit, error) {
	var a AutoTakeProfit
	_, err := s.store.Setting(ctx, userID, "auto_take_profit", &a)
	return a, err
}

// RequestAutoTakeProfit creates the approval for the standing rule.
func (s *Service) RequestAutoTakeProfit(ctx context.Context, userID string, pct float64) (*Pending, error) {
	if pct < 0 || pct > 50 {
		return nil, errors.New("pct must be between 0 (off) and 50")
	}
	cur, err := s.AutoTP(ctx, userID)
	if err != nil {
		return nil, err
	}
	p := Payload{Pct: &pct}
	if pct == 0 {
		p.Title = "Turn off automatic take-profit"
		p.Summary = []string{fmt.Sprintf("Stop adding take-profits automatically (now %.2f%%). Take-profits already placed stay.", cur.Pct)}
		return s.request(ctx, userID, "set_auto_take_profit", p)
	}
	p.Title = fmt.Sprintf("Automatic take-profit at %+.2f%%", pct)
	p.Summary = []string{
		fmt.Sprintf("Every open position without a take-profit gets one at %.2f%% price move in its favour from its entry, "+
			"placed at Capital.com (it fills even if TradingFloor is down).", pct),
		"Applies to positions opened anywhere (TradingFloor or the Capital.com app), checked every minute.",
		"A position already past that level is closed at market.",
		"Positions where you set or remove a take-profit yourself are left alone. You'll get a message for every action."}
	if cur.Pct > 0 {
		p.Summary = append(p.Summary, fmt.Sprintf("Replaces the current rule (%.2f%%) for positions not handled yet.", cur.Pct))
	}
	return s.request(ctx, userID, "set_auto_take_profit", p)
}

// RequestApproveAccess lets an owner approve someone's access request.
func (s *Service) RequestApproveAccess(ctx context.Context, ownerID, targetID string) (*Pending, error) {
	if err := s.requireOwner(ctx, ownerID); err != nil {
		return nil, err
	}
	r, err := s.store.AccessRequestFor(ctx, targetID)
	if err != nil || r.Status != "pending" {
		return nil, errors.New("no pending access request for that user (list_access_requests shows them)")
	}
	p := Payload{Title: "Approve access for " + r.Name, Target: targetID, Summary: []string{
		"Name: " + r.Name, "Email (self-reported): " + r.Email,
		"Requested: " + r.CreatedAt.Format("2006-01-02 15:04 UTC"),
		"They become a member: their assistant can use TradingFloor and they can connect their own Capital.com account."}}
	if r.Note != "" {
		p.Summary = append(p.Summary[:2], append([]string{"Note (from them): " + r.Note}, p.Summary[2:]...)...)
	}
	return s.request(ctx, ownerID, "approve_access", p)
}

func (s *Service) requireOwner(ctx context.Context, userID string) error {
	u, err := s.store.User(ctx, userID)
	if err != nil || u.Role != "owner" {
		return errors.New("only the owner can do this")
	}
	return nil
}

// RejectAccess refuses a request at once (it only removes access, so no passkey).
func (s *Service) RejectAccess(ctx context.Context, ownerID, targetID string) error {
	if err := s.requireOwner(ctx, ownerID); err != nil {
		return err
	}
	if err := s.store.DecideAccess(ctx, targetID, false); err != nil {
		return err
	}
	_ = s.store.Audit(ctx, ownerID, "user:"+ownerID, "access.rejected", map[string]string{"user": targetID})
	return nil
}

// RequestLimits creates the approval to change the limits.
func (s *Service) RequestLimits(ctx context.Context, userID string, l Limits) (*Pending, error) {
	if l.MaxOpenPositions < 0 || l.MaxTradesPerDay < 0 || l.DailyLossLimitPct < 0 || l.MaxMarginPct < 0 || l.MaxMarginPct > 100 {
		return nil, errors.New("limits must be zero (off) or positive; max_margin_pct at most 100")
	}
	if l.Timezone == "" {
		l.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(l.Timezone); err != nil || strings.EqualFold(l.Timezone, "local") {
		return nil, fmt.Errorf("unknown time zone %q; use an IANA name such as America/Mexico_City", l.Timezone)
	}
	cur, err := s.Limits(ctx, userID)
	if err != nil {
		return nil, err
	}
	p := Payload{Title: "Change trading limits", Limits: &l, Summary: []string{
		fmt.Sprintf("Max open positions: %d -> %d", cur.MaxOpenPositions, l.MaxOpenPositions),
		fmt.Sprintf("Max trades per day: %d -> %d", cur.MaxTradesPerDay, l.MaxTradesPerDay),
		fmt.Sprintf("Daily loss limit: %.1f%% -> %.1f%% of balance", cur.DailyLossLimitPct, l.DailyLossLimitPct),
		fmt.Sprintf("Max margin per trade: %.0f%% -> %.0f%% of available", cur.MaxMarginPct, l.MaxMarginPct),
		fmt.Sprintf("Trading day (daily limits reset at midnight): %s -> %s", cur.location(), l.Timezone)}}
	return s.request(ctx, userID, "set_limits", p)
}

func (s *Service) RequestResume(ctx context.Context, userID string) (*Pending, error) {
	h, err := s.Halt(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !h.Halted {
		return nil, errors.New("trading is not halted")
	}
	return s.request(ctx, userID, "resume_trading", Payload{Title: "Resume trading",
		Summary: []string{"Allow new trades and changes again (halted since " + h.Since.Format("2006-01-02 15:04 UTC") + ")"}})
}

// Result is what an executed approval reports.
type Result struct {
	Message      string                `json:"message"`
	Confirmation *capital.Confirmation `json:"confirmation,omitempty"`
	Error        string                `json:"error,omitempty"`
}

// Execute runs an approved action. It is called once per approval.
func (s *Service) Execute(ctx context.Context, a *store.Approval) (any, error) {
	var p Payload
	if err := jsonUnmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	userID := a.UserID
	switch a.Action {
	case "resume_trading":
		if err := s.store.PutSetting(ctx, userID, "halt", HaltState{}); err != nil {
			return nil, err
		}
		return Result{Message: "Trading resumed."}, nil
	case "set_auto_take_profit":
		if p.Pct == nil {
			return nil, errors.New("no percentage in request")
		}
		if err := s.store.PutSetting(ctx, userID, "auto_take_profit", AutoTakeProfit{Pct: *p.Pct}); err != nil {
			return nil, err
		}
		if *p.Pct == 0 {
			return Result{Message: "Automatic take-profit is off."}, nil
		}
		return Result{Message: fmt.Sprintf("Automatic take-profit at %.2f%% is on; open positions get it within a minute.", *p.Pct)}, nil
	case "approve_access":
		if err := s.requireOwner(ctx, userID); err != nil {
			return nil, err
		}
		if err := s.store.DecideAccess(ctx, p.Target, true); err != nil {
			return nil, err
		}
		if s.pub != nil {
			s.pub.Publish(ctx, p.Target, events.Update{Kind: "access_approved", Title: "Welcome to TradingFloor",
				Text: "Your access was approved. Connect your Capital.com account at " + s.publicURL + "/connect " +
					"(never type keys or passwords in the chat), then ask your assistant what TradingFloor can do."})
		}
		return Result{Message: "Access approved."}, nil
	case "set_setting":
		if p.Setting == nil || !protectedSettings[p.Setting.Key] {
			return nil, errors.New("no protected setting in request")
		}
		if err := s.requireOwner(ctx, userID); err != nil {
			return nil, err
		}
		if err := s.store.PutSetting(ctx, userID, p.Setting.Key, p.Setting.Value); err != nil {
			return nil, err
		}
		if s.pub != nil {
			s.pub.Publish(ctx, userID, events.Update{Kind: "autopilot_setting", Title: p.Title, Text: p.Setting.Done})
		}
		return Result{Message: p.Setting.Done}, nil
	case "set_limits":
		if p.Limits == nil {
			return nil, errors.New("no limits in request")
		}
		if err := s.store.PutSetting(ctx, userID, "limits", p.Limits); err != nil {
			return nil, err
		}
		return Result{Message: "Limits updated."}, nil
	}

	if h, err := s.Halt(ctx, userID); err != nil {
		return nil, err
	} else if h.Halted && a.Action != "close_position" && a.Action != "set_stop" && a.Action != "set_take_profit" &&
		a.Action != "set_trailing_stop" && a.Action != "set_breakeven" {
		// Closing, stops and take-profits only reduce or lock in risk, so they still run.
		return nil, fmt.Errorf("trading is halted (%s)", h.Reason)
	}
	if h, ok := s.handlers[a.Action]; ok {
		if err := s.requireOwner(ctx, userID); err != nil {
			return nil, err
		}
		msg, err := h(ctx, userID, p.Data)
		if err != nil {
			return nil, err
		}
		return Result{Message: msg}, nil
	}
	b, err := s.brokers.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	switch a.Action {
	case "place_trade":
		if p.Order == nil {
			return nil, errors.New("no order in request")
		}
		accts, err := b.Accounts(ctx)
		if err != nil {
			return nil, err
		}
		acct, err := preferred(accts)
		if err != nil {
			return nil, err
		}
		l, err := s.Limits(ctx, userID)
		if err != nil {
			return nil, err
		}
		vs, err := s.checkRisk(ctx, userID, b, l, acct)
		if err != nil {
			return nil, err
		}
		allowed := map[string]bool{}
		for _, r := range p.Overrides {
			allowed[r] = true
		}
		var still []Violation
		for _, v := range vs {
			if !allowed[v.Rule] {
				still = append(still, v)
			}
		}
		if len(still) > 0 {
			return nil, fmt.Errorf("limit (not overridden in this approval): %s", still[0].Text)
		}
		if len(p.Overrides) > 0 {
			_ = s.store.Audit(ctx, userID, "passkey", "limit.override", map[string]any{"approval": a.ID, "rules": p.Overrides})
		}
		cf, err := b.Open(ctx, *p.Order)
		if err != nil {
			return Result{Confirmation: cf}, err
		}
		dealID := cf.DealID
		for _, d := range cf.AffectedDeals {
			if d.DealID != "" {
				dealID = d.DealID
				break
			}
		}
		if acc, err := s.store.DefaultBrokerAccount(ctx, userID); err == nil {
			if err := s.store.RecordTrade(ctx, &store.Trade{UserID: userID, BrokerAccountID: acc.ID, DealID: dealID,
				Epic: p.Order.Epic, Direction: p.Order.Direction, Size: p.Order.Size, EntryPrice: cf.Level,
				StopLevel: p.Order.StopLevel, Status: "open", Meta: map[string]string{"approval": a.ID}}); err != nil {
				s.log.Error("record trade", "err", err)
			}
		}
		return Result{Message: fmt.Sprintf("Filled: %s %s %s at %s (deal %s)", p.Order.Direction, fmtNum(cf.Size), p.Order.Epic,
			fmtNum(cf.Level), dealID), Confirmation: cf}, nil

	case "close_position":
		cf, err := b.Close(ctx, p.DealID)
		if err != nil {
			return Result{Confirmation: cf}, err
		}
		_ = s.store.MarkTradeClosed(ctx, userID, p.DealID, cf.Level)
		return Result{Message: fmt.Sprintf("Closed %s at %s", p.Epic, fmtNum(cf.Level)), Confirmation: cf}, nil

	case "set_stop", "remove_stop":
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		pos := findPosition(ps, p.DealID)
		if pos == nil {
			return nil, errors.New("the position is no longer open")
		}
		// Keep the current take-profit; only the stop changes.
		cf, err := b.UpdateLevels(ctx, p.DealID, p.Stop, pos.ProfitLevel)
		if err != nil {
			return Result{Confirmation: cf}, err
		}
		msg := "Stop removed on " + p.Epic
		if p.Stop != nil {
			msg = "Stop set at " + fmtNum(*p.Stop) + " on " + p.Epic
		}
		// Read back: report what Capital.com now holds.
		if ps, err := b.Positions(ctx); err == nil {
			if now := findPosition(ps, p.DealID); now != nil {
				switch {
				case now.StopLevel == nil && p.Stop != nil:
					msg += " (warning: the position shows no stop yet; check list_positions)"
				case now.StopLevel != nil && p.Stop == nil:
					msg += " (warning: the position still shows a stop at " + fmtNum(*now.StopLevel) + ")"
				case now.StopLevel != nil:
					msg += " (confirmed: stop " + fmtNum(*now.StopLevel) + ")"
				default:
					msg += " (confirmed: no stop)"
				}
			}
		}
		return Result{Message: msg, Confirmation: cf}, nil

	case "set_trailing_stop":
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		pos := findPosition(ps, p.DealID)
		if pos == nil || p.Trail == nil {
			return nil, errors.New("the position is no longer open")
		}
		cf, err := b.SetTrailing(ctx, p.DealID, *p.Trail, pos.ProfitLevel)
		if err != nil {
			return Result{Confirmation: cf}, fmt.Errorf("%w (if Capital.com says trailing stops are off, enable them in the "+
				"Capital.com platform settings)", err)
		}
		msg := fmt.Sprintf("Trailing stop %s behind the price on %s", fmtNum(*p.Trail), p.Epic)
		if ps, err := b.Positions(ctx); err == nil {
			if now := findPosition(ps, p.DealID); now != nil {
				if now.Trailing {
					msg += " (confirmed"
					if now.StopLevel != nil {
						msg += ", stop now at " + fmtNum(*now.StopLevel)
					}
					msg += ")"
				} else {
					msg += " (warning: the position doesn't show a trailing stop yet; check list_positions)"
				}
			}
		}
		return Result{Message: msg, Confirmation: cf}, nil

	case "set_breakeven":
		if p.Pct == nil {
			return nil, errors.New("no trigger in request")
		}
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		pos := findPosition(ps, p.DealID)
		if pos == nil {
			return nil, errors.New("the position is no longer open")
		}
		rules, err := s.stopRules(ctx, userID)
		if err != nil {
			return nil, err
		}
		rules[p.DealID] = BreakevenRule{DealID: p.DealID, Epic: p.Epic, TriggerPct: *p.Pct, Created: s.now().UTC()}
		if err := s.store.PutSetting(ctx, userID, "breakeven_rules", rules); err != nil {
			return nil, err
		}
		return Result{Message: fmt.Sprintf("Breakeven rule on: the stop moves to %s once %s is %.2f%% in profit.",
			fmtNum(pos.Level), p.Epic, *p.Pct)}, nil

	case "set_take_profit", "remove_take_profit":
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		pos := findPosition(ps, p.DealID)
		if pos == nil {
			return nil, errors.New("the position is no longer open")
		}
		// The user decided this position's take-profit: the automatic rule leaves it alone.
		_ = s.markManualTP(ctx, userID, p.DealID, true)
		cf, err := b.UpdateLevels(ctx, p.DealID, pos.StopLevel, p.Profit)
		if err != nil {
			return Result{Confirmation: cf}, err
		}
		msg := "Take-profit removed on " + p.Epic
		if p.Profit != nil {
			msg = "Take-profit set at " + fmtNum(*p.Profit) + " on " + p.Epic
		}
		if ps, err := b.Positions(ctx); err == nil {
			if now := findPosition(ps, p.DealID); now != nil {
				switch {
				case now.ProfitLevel == nil && p.Profit != nil:
					msg += " (warning: the position shows no take-profit yet; check list_positions)"
				case now.ProfitLevel != nil && p.Profit == nil:
					msg += " (warning: the position still shows a take-profit at " + fmtNum(*now.ProfitLevel) + ")"
				case now.ProfitLevel != nil:
					msg += " (confirmed: take-profit " + fmtNum(*now.ProfitLevel) + ")"
				default:
					msg += " (confirmed: no take-profit)"
				}
			}
		}
		return Result{Message: msg, Confirmation: cf}, nil
	}
	return nil, fmt.Errorf("unknown action %q", a.Action)
}

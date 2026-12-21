package auto

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
)

// Executor is the Execution Service's logic (spec §8): every broker write
// is recorded under an idempotency key before it is sent, so a repeated
// request cannot act twice; an unconfirmed outcome is settled by reading the
// account, never by sending again; prices, slippage and broker latency are
// recorded. In production it runs inside the separate tradingbud-execution
// service, the only component that writes to Capital.com; other components
// set Remote and send it requests.
type Executor struct {
	Store  *store.Store
	Remote Remote // set in services that must not write to the broker themselves
}

// Remote sends execution requests to the execution service.
type Remote interface {
	Execute(ctx context.Context, r Request) (*store.Execution, error)
}

// Execution actions and authorizations.
const (
	ActOpen    = "OPEN_POSITION"
	ActClose   = "CLOSE_POSITION"
	ActProtect = "MODIFY_PROTECTION"
	ActTrail   = "SET_TRAILING"

	AuthPolicy = "POLICY" // within the autopilot's risk policy (or a passkey-approved exception)
	AuthClient = "CLIENT" // requested by the user's own approved action or rule (manual trading)
)

// Execution statuses.
const (
	ExecDone    = "done"
	ExecFailed  = "failed"
	ExecUnknown = "unknown" // sent, unconfirmed, and not found in the account: a person must look
)

// Request is one broker operation.
type Request struct {
	UserID        string   `json:"user_id"`
	Key           string   `json:"idempotency_key"`
	Action        string   `json:"action"`
	Authorization string   `json:"authorization"`
	CandidateID   string   `json:"candidate_id,omitempty"`
	Epic          string   `json:"epic,omitempty"`
	Direction     string   `json:"direction,omitempty"`
	Size          float64  `json:"size,omitempty"`
	Stop          *float64 `json:"stop_loss,omitempty"`
	Target        *float64 `json:"take_profit,omitempty"`
	EntryMin      float64  `json:"entry_min,omitempty"`
	EntryMax      float64  `json:"entry_max,omitempty"`
	MaxSlippage   float64  `json:"max_slippage,omitempty"`
	DealID        string   `json:"deal_id,omitempty"`
	TrailDistance float64  `json:"trail_distance,omitempty"`
}

// OpenOrder is an authorized autopilot entry (sized by the Risk Engine).
type OpenOrder struct {
	UserID, Key, CandidateID string
	Epic, Direction          string
	Size, Stop, Target       float64
	EntryMin, EntryMax       float64 // acceptable fill range
	MaxSlippage              float64 // price units beyond the range still accepted
}

func timeMs(t time.Time) int64 { return time.Since(t).Milliseconds() }

func f64(v float64) *float64 { return &v }

// Open places an autopilot market order with its stop and target attached.
func (x *Executor) Open(ctx context.Context, b brokers.Client, o OpenOrder) (*store.Execution, error) {
	if o.Stop <= 0 || o.Target <= 0 {
		return nil, errors.New("execution: every autopilot trade needs a stop loss and a target")
	}
	return x.Execute(ctx, b, Request{UserID: o.UserID, Key: o.Key, Action: ActOpen, Authorization: AuthPolicy,
		CandidateID: o.CandidateID, Epic: o.Epic, Direction: o.Direction, Size: o.Size, Stop: f64(o.Stop), Target: f64(o.Target),
		EntryMin: o.EntryMin, EntryMax: o.EntryMax, MaxSlippage: o.MaxSlippage})
}

// Close closes a position by deal id.
func (x *Executor) Close(ctx context.Context, b brokers.Client, userID, key, epic, dealID string) (*store.Execution, error) {
	return x.Execute(ctx, b, Request{UserID: userID, Key: key, Action: ActClose, Authorization: AuthPolicy, Epic: epic,
		DealID: dealID})
}

// Protect moves a position's stop and/or target.
func (x *Executor) Protect(ctx context.Context, b brokers.Client, userID, key, epic, dealID string, stop, target *float64) (*store.Execution, error) {
	if stop == nil && target == nil {
		return nil, errors.New("execution: nothing to change")
	}
	return x.Execute(ctx, b, Request{UserID: userID, Key: key, Action: ActProtect, Authorization: AuthPolicy, Epic: epic,
		DealID: dealID, Stop: stop, Target: target})
}

// Execute runs one request: forwarded to the execution service when Remote
// is set, else against the broker here.
func (x *Executor) Execute(ctx context.Context, b brokers.Client, r Request) (e *store.Execution, err error) {
	ctx, span := tracing.Start(ctx, "execution."+r.Action, tracing.S("key", r.Key), tracing.S("epic", r.Epic),
		tracing.S("authorization", r.Authorization), tracing.B("remote", x.Remote != nil))
	defer func() {
		if e != nil {
			span.SetAttributes(tracing.S("status", e.Status), tracing.F("slippage", e.Slippage), tracing.I("broker_ms", int(e.BrokerMs)))
		}
		tracing.End(span, err)
	}()
	if x.Remote != nil {
		return x.Remote.Execute(ctx, r)
	}
	switch r.Action {
	case ActOpen:
		return x.open(ctx, b, r)
	case ActClose:
		return x.close(ctx, b, r)
	case ActProtect, ActTrail:
		return x.protect(ctx, b, r)
	}
	return nil, fmt.Errorf("execution: unknown action %q", r.Action)
}

func (x *Executor) open(ctx context.Context, b brokers.Client, o Request) (*store.Execution, error) {
	if o.Authorization == AuthPolicy && (o.Stop == nil || o.Target == nil) {
		return nil, errors.New("execution: every autopilot trade needs a stop loss and a target")
	}
	if o.Size <= 0 || (o.Direction != "BUY" && o.Direction != "SELL") {
		return nil, errors.New("execution: bad size or direction")
	}
	q, err := b.Quote(ctx, o.Epic)
	if err != nil {
		return nil, fmt.Errorf("execution: fresh quote: %w", err)
	}
	price, sign := q.Offer, 1.0
	if o.Direction == "SELL" {
		price, sign = q.Bid, -1
	}
	order := capital.OrderRequest{Epic: o.Epic, Direction: o.Direction, Size: o.Size, StopLevel: o.Stop, ProfitLevel: o.Target}
	e := &store.Execution{Key: o.Key, UserID: o.UserID, CandidateID: o.CandidateID, Action: ActOpen, Epic: o.Epic,
		RequestedPrice: price, Request: order}
	if err := x.Store.StartExecution(ctx, e); err != nil {
		return nil, err // store.ErrDuplicate: already requested
	}
	if q.MarketStatus != "" && q.MarketStatus != "TRADEABLE" {
		return x.finish(ctx, e, ExecFailed, "", 0, 0, "market is "+q.MarketStatus)
	}
	if o.EntryMax > 0 && (price < o.EntryMin-o.MaxSlippage || price > o.EntryMax+o.MaxSlippage) {
		return x.finish(ctx, e, ExecFailed, "", 0, 0,
			fmt.Sprintf("price %v is outside the entry range %v-%v", price, o.EntryMin, o.EntryMax))
	}
	// A stop or target the price has already passed would close at once.
	if (o.Stop != nil && (*o.Stop-price)*sign >= 0) || (o.Target != nil && (*o.Target-price)*sign <= 0) {
		return x.finish(ctx, e, ExecFailed, "", 0, 0, "the price is already beyond the stop or target")
	}
	before, err := b.Positions(ctx)
	if err != nil {
		return x.finish(ctx, e, ExecFailed, "", 0, 0, "positions before sending: "+err.Error())
	}
	known := map[string]bool{}
	for _, p := range before {
		known[p.DealID] = true
	}
	t0 := time.Now()
	cf, err := b.Open(ctx, order)
	e.BrokerMs = timeMs(t0)
	if cf != nil {
		e.Confirmation = cf
	}
	switch {
	case errors.Is(err, capital.ErrUnconfirmed):
		// Find the deal in the account instead of sending again.
		after, perr := b.Positions(ctx)
		if perr == nil {
			for _, p := range after {
				if !known[p.DealID] && p.Epic == o.Epic && p.Direction == o.Direction && math.Abs(p.Size-o.Size) < 1e-9 {
					e.Confirmation = &capital.Confirmation{DealID: p.DealID, DealStatus: "ACCEPTED", Status: "OPEN", Epic: p.Epic,
						Direction: p.Direction, Size: p.Size, Level: p.Level}
					return x.finish(ctx, e, ExecDone, p.DealID, p.Level, (p.Level-price)*sign, "confirmed from positions")
				}
			}
		}
		return x.finish(ctx, e, ExecUnknown, "", 0, 0, "sent but not confirmed and not found in positions; check the account")
	case err != nil:
		return x.finish(ctx, e, ExecFailed, "", 0, 0, err.Error())
	}
	dealID := cf.DealID
	for _, d := range cf.AffectedDeals {
		if d.Status == "OPENED" {
			dealID = d.DealID
		}
	}
	return x.finish(ctx, e, ExecDone, dealID, cf.Level, (cf.Level-price)*sign, "")
}

func (x *Executor) close(ctx context.Context, b brokers.Client, r Request) (*store.Execution, error) {
	e := &store.Execution{Key: r.Key, UserID: r.UserID, Action: ActClose, Epic: r.Epic, Request: map[string]string{"deal_id": r.DealID}}
	if err := x.Store.StartExecution(ctx, e); err != nil {
		return nil, err
	}
	t0 := time.Now()
	cf, err := b.Close(ctx, r.DealID)
	e.BrokerMs = timeMs(t0)
	if cf != nil {
		e.Confirmation = cf
	}
	if errors.Is(err, capital.ErrUnconfirmed) {
		if open, perr := hasPosition(ctx, b, r.DealID); perr == nil && !open {
			return x.finish(ctx, e, ExecDone, r.DealID, 0, 0, "confirmed from positions")
		}
		return x.finish(ctx, e, ExecUnknown, r.DealID, 0, 0, "close sent but not confirmed; check the account")
	}
	if err != nil {
		return x.finish(ctx, e, ExecFailed, r.DealID, 0, 0, err.Error())
	}
	return x.finish(ctx, e, ExecDone, r.DealID, cf.Level, 0, "")
}

// protect sets the stop and target (the caller decides which; nil follows
// Capital.com's rules), or a trailing stop.
func (x *Executor) protect(ctx context.Context, b brokers.Client, r Request) (*store.Execution, error) {
	e := &store.Execution{Key: r.Key, UserID: r.UserID, Action: r.Action, Epic: r.Epic,
		Request: map[string]any{"deal_id": r.DealID, "stop": r.Stop, "target": r.Target, "trail_distance": r.TrailDistance}}
	if err := x.Store.StartExecution(ctx, e); err != nil {
		return nil, err
	}
	t0 := time.Now()
	var cf *capital.Confirmation
	var err error
	if r.Action == ActTrail {
		cf, err = b.SetTrailing(ctx, r.DealID, r.TrailDistance, r.Target)
	} else {
		cf, err = b.UpdateLevels(ctx, r.DealID, r.Stop, r.Target)
	}
	e.BrokerMs = timeMs(t0)
	if cf != nil {
		e.Confirmation = cf
	}
	if errors.Is(err, capital.ErrUnconfirmed) {
		return x.finish(ctx, e, ExecUnknown, r.DealID, 0, 0, "update sent but not confirmed; the next pass re-reads the levels")
	}
	if err != nil {
		return x.finish(ctx, e, ExecFailed, r.DealID, 0, 0, err.Error())
	}
	return x.finish(ctx, e, ExecDone, r.DealID, 0, 0, "")
}

func hasPosition(ctx context.Context, b brokers.Client, dealID string) (bool, error) {
	ps, err := b.Positions(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range ps {
		if p.DealID == dealID {
			return true, nil
		}
	}
	return false, nil
}

func (x *Executor) finish(ctx context.Context, e *store.Execution, status, dealID string, level, slip float64, msg string) (*store.Execution, error) {
	e.Status, e.DealID, e.ExecutedPrice, e.Slippage, e.Error = status, dealID, level, round(slip, 6), msg
	if status == ExecDone {
		e.Error = ""
	}
	if err := x.Store.FinishExecution(ctx, e); err != nil {
		return e, err
	}
	if status != ExecDone {
		return e, fmt.Errorf("execution %s: %s", status, msg)
	}
	return e, nil
}

package live

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// Account is the owner's Capital.com account as the dashboard shows it.
type Account struct {
	Currency  string             `json:"currency"`
	Balance   float64            `json:"balance"`
	Equity    float64            `json:"equity"`      // balance plus open profit or loss
	OpenPnL   float64            `json:"open_pnl"`    // unrealized, in the account currency
	Available float64            `json:"available"`   // free to open new trades
	Margin    float64            `json:"margin_used"` // equity minus available
	Positions []capital.Position `json:"positions"`
	UpdatedAt time.Time          `json:"updated_at"`
	Error     string             `json:"error,omitempty"`
}

// Fetcher reads the account and its open positions from the broker.
type Fetcher func(ctx context.Context) (capital.Account, []capital.Position, error)

// AccountCache is the one place that reads the owner's balance and positions
// from Capital.com. Every page and the monitor read the cache instead of the
// broker, so the number of API calls doesn't grow with viewers. It refreshes
// every Fast while a position is open, every Slow otherwise, and at once
// after a trade, close or stop change (Invalidate).
type AccountCache struct {
	Fetch      Fetcher
	Hub        *Hub
	Fast, Slow time.Duration
	// MinGap is the shortest time between two broker reads, however many
	// invalidations arrive (they are coalesced).
	MinGap time.Duration

	mu   sync.RWMutex
	snap Account
	kick chan struct{}
	once sync.Once
}

func (c *AccountCache) init() {
	c.once.Do(func() {
		c.kick = make(chan struct{}, 1)
		if c.Fast <= 0 {
			c.Fast = 5 * time.Second
		}
		if c.Slow <= 0 {
			c.Slow = time.Minute
		}
		if c.MinGap <= 0 {
			c.MinGap = 2 * time.Second
		}
	})
}

// Get is the latest snapshot (zero before the first read).
func (c *AccountCache) Get() Account {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snap
}

// Invalidate asks for a fresh read now (after a trade, close or stop change).
func (c *AccountCache) Invalidate() {
	c.init()
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// Run refreshes the cache until ctx ends.
func (c *AccountCache) Run(ctx context.Context) {
	c.init()
	var last time.Time
	for {
		if gap := time.Since(last); gap < c.MinGap {
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.MinGap - gap):
			}
		}
		last = time.Now()
		c.Refresh(ctx)
		wait := c.Slow
		if len(c.Get().Positions) > 0 {
			wait = c.Fast
		}
		select {
		case <-ctx.Done():
			return
		case <-c.kick:
		case <-time.After(wait):
		}
	}
}

// Refresh reads the broker once and publishes the snapshot if it changed.
func (c *AccountCache) Refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	a, ps, err := c.Fetch(ctx)
	now := time.Now().UTC()
	c.mu.Lock()
	prev := c.snap
	if err != nil {
		// Keep the last good numbers and say they are stale.
		c.snap.Error, c.snap.UpdatedAt = err.Error(), now
	} else {
		var upl float64
		for i := range ps {
			upl += ps[i].UPL
			ps[i].PnLCurrency = a.Currency
		}
		// Capital.com's "balance" is already the account value (deposit plus
		// open profit/loss); the settled cash balance is "deposit".
		eq := a.Balance
		cash := a.Deposit
		if cash == 0 {
			cash = a.Balance - upl
		}
		c.snap = Account{Currency: a.Currency, Balance: round2(cash), Equity: round2(eq), OpenPnL: round2(upl),
			Available: a.Available, Margin: round2(math.Max(0, eq-a.Available)), Positions: ps, UpdatedAt: now}
	}
	snap := c.snap
	c.mu.Unlock()
	if c.Hub != nil && (changed(prev, snap) || prev.UpdatedAt.IsZero()) {
		c.Hub.Publish(Event{Type: "account", Data: snap})
	}
}

func changed(a, b Account) bool {
	if a.Balance != b.Balance || a.OpenPnL != b.OpenPnL || a.Available != b.Available || a.Error != b.Error ||
		len(a.Positions) != len(b.Positions) {
		return true
	}
	for i := range a.Positions {
		x, y := a.Positions[i], b.Positions[i]
		if x.DealID != y.DealID || x.UPL != y.UPL || x.Bid != y.Bid || x.Offer != y.Offer || !eqp(x.StopLevel, y.StopLevel) ||
			!eqp(x.ProfitLevel, y.ProfitLevel) {
			return true
		}
	}
	return false
}

func eqp(a, b *float64) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func round2(v float64) float64 { return math.Round(v*100) / 100 }

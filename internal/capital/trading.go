package capital

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MarketRules are the dealing rules and margin for one market.
type MarketRules struct {
	Epic             string  `json:"epic"`
	Name             string  `json:"name"`
	Currency         string  `json:"currency"`
	MarginFactor     float64 `json:"margin_factor_pct"`
	MinDealSize      float64 `json:"min_deal_size"`
	MaxDealSize      float64 `json:"max_deal_size"`
	MinSizeIncrement float64 `json:"min_size_increment"`
	MinStopDistance  float64 `json:"min_stop_distance"`
	StopDistanceUnit string  `json:"min_stop_distance_unit"`
	Bid              float64 `json:"bid"`
	Offer            float64 `json:"offer"`
	MarketStatus     string  `json:"market_status"`
	Decimals         int     `json:"price_decimals"`
	TrailingAllowed  bool    `json:"trailing_stops_allowed"`
	Type             string  `json:"type"` // COMMODITIES, CURRENCIES, INDICES, SHARES, CRYPTOCURRENCIES
	// Overnight funding in % of the position value per charge (negative = you
	// pay, positive = you're paid); nil when Capital.com doesn't publish it.
	FundingLongPct  *float64 `json:"overnight_funding_long_pct,omitempty"`
	FundingShortPct *float64 `json:"overnight_funding_short_pct,omitempty"`
}

// Preferences are the account's trading mode and leverage per asset class.
type Preferences struct {
	HedgingMode bool           `json:"hedging_mode"`
	Leverages   map[string]int `json:"leverages"` // asset class -> current leverage, e.g. COMMODITIES: 20
}

// Preferences returns the account's current leverages (what Capital.com
// actually uses for margin, rather than the market's default margin factor).
func (c *Client) Preferences(ctx context.Context) (*Preferences, error) {
	var r struct {
		HedgingMode bool `json:"hedgingMode"`
		Leverages   map[string]struct {
			Current int `json:"current"`
		} `json:"leverages"`
	}
	if err := c.get(ctx, "/api/v1/accounts/preferences", nil, &r); err != nil {
		return nil, err
	}
	p := &Preferences{HedgingMode: r.HedgingMode, Leverages: map[string]int{}}
	for k, v := range r.Leverages {
		if v.Current > 0 {
			p.Leverages[k] = v.Current
		}
	}
	return p, nil
}

// MarginPct is the margin requirement in % of notional for this market on
// this account: 100/leverage when the account sets one for the asset class,
// otherwise the market's default margin factor.
func MarginPct(m *MarketRules, p *Preferences) float64 {
	if p != nil && m.Type != "" {
		if lev := p.Leverages[m.Type]; lev > 0 {
			return 100 / float64(lev)
		}
	}
	return m.MarginFactor
}

type ruleValue struct {
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

func (c *Client) Market(ctx context.Context, epic string) (*MarketRules, error) {
	var r struct {
		Instrument struct {
			Epic, Name, Currency, Type string
			MarginFactor               float64 `json:"marginFactor"`
			MarginFactorUnit           string  `json:"marginFactorUnit"`
			OvernightFee               *struct {
				LongRate  *float64 `json:"longRate"`
				ShortRate *float64 `json:"shortRate"`
			} `json:"overnightFee"`
		} `json:"instrument"`
		DealingRules struct {
			MinDealSize             ruleValue `json:"minDealSize"`
			MaxDealSize             ruleValue `json:"maxDealSize"`
			MinSizeIncrement        ruleValue `json:"minSizeIncrement"`
			MinStopOrProfitDistance ruleValue `json:"minStopOrProfitDistance"`
			TrailingStopsPreference string    `json:"trailingStopsPreference"`
		} `json:"dealingRules"`
		Snapshot struct {
			MarketStatus        string  `json:"marketStatus"`
			Bid                 float64 `json:"bid"`
			Offer               float64 `json:"offer"`
			DecimalPlacesFactor int     `json:"decimalPlacesFactor"`
		} `json:"snapshot"`
	}
	if err := c.get(ctx, "/api/v1/markets/"+url.PathEscape(epic), nil, &r); err != nil {
		return nil, err
	}
	m := &MarketRules{Epic: epic, Name: r.Instrument.Name, Currency: r.Instrument.Currency,
		MarginFactor: r.Instrument.MarginFactor, MinDealSize: r.DealingRules.MinDealSize.Value,
		MaxDealSize: r.DealingRules.MaxDealSize.Value, MinSizeIncrement: r.DealingRules.MinSizeIncrement.Value,
		MinStopDistance: r.DealingRules.MinStopOrProfitDistance.Value, StopDistanceUnit: r.DealingRules.MinStopOrProfitDistance.Unit,
		Bid: r.Snapshot.Bid, Offer: r.Snapshot.Offer, MarketStatus: r.Snapshot.MarketStatus, Decimals: r.Snapshot.DecimalPlacesFactor,
		TrailingAllowed: r.DealingRules.TrailingStopsPreference != "NOT_AVAILABLE", Type: r.Instrument.Type}
	if f := r.Instrument.OvernightFee; f != nil {
		m.FundingLongPct, m.FundingShortPct = f.LongRate, f.ShortRate
	}
	if r.Instrument.MarginFactorUnit != "" && r.Instrument.MarginFactorUnit != "PERCENTAGE" {
		m.MarginFactor = 0 // unknown unit: margin is not estimated
	}
	return m, nil
}

// OrderRequest opens a market position. Stop and profit levels are optional.
type OrderRequest struct {
	Epic        string   `json:"epic"`
	Direction   string   `json:"direction"` // BUY or SELL
	Size        float64  `json:"size"`
	StopLevel   *float64 `json:"stopLevel,omitempty"`
	ProfitLevel *float64 `json:"profitLevel,omitempty"`
}

// Confirmation is Capital.com's final word on a deal.
type Confirmation struct {
	DealReference string  `json:"deal_reference"`
	DealID        string  `json:"deal_id"`
	DealStatus    string  `json:"deal_status"` // ACCEPTED or REJECTED
	Status        string  `json:"status"`      // OPEN, CLOSED, AMENDED, DELETED
	Reason        string  `json:"reason,omitempty"`
	Epic          string  `json:"epic"`
	Direction     string  `json:"direction"`
	Size          float64 `json:"size"`
	Level         float64 `json:"level"`
	Date          string  `json:"date"`
	AffectedDeals []struct {
		DealID string `json:"dealId"`
		Status string `json:"status"`
	} `json:"affected_deals,omitempty"`
}

// ErrUnconfirmed means the request was sent but its outcome is unknown: check
// positions before trying again.
var ErrUnconfirmed = errors.New("capital.com accepted the request but did not confirm it")

func (c *Client) confirm(ctx context.Context, ref string) (*Confirmation, error) {
	var r struct {
		Date          string  `json:"date"`
		Status        string  `json:"status"`
		DealStatus    string  `json:"dealStatus"`
		Reason        string  `json:"reason"`
		Epic          string  `json:"epic"`
		DealReference string  `json:"dealReference"`
		DealID        string  `json:"dealId"`
		Level         float64 `json:"level"`
		Size          float64 `json:"size"`
		Direction     string  `json:"direction"`
		AffectedDeals []struct {
			DealID string `json:"dealId"`
			Status string `json:"status"`
		} `json:"affectedDeals"`
	}
	var err error
	for i := 0; i < 5; i++ {
		if err = c.get(ctx, "/api/v1/confirms/"+url.PathEscape(ref), nil, &r); err == nil {
			cf := &Confirmation{DealReference: ref, DealID: r.DealID, DealStatus: r.DealStatus, Status: r.Status,
				Reason: r.Reason, Epic: r.Epic, Direction: r.Direction, Size: r.Size, Level: r.Level, Date: r.Date}
			cf.AffectedDeals = r.AffectedDeals
			return cf, nil
		}
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return nil, fmt.Errorf("%w (reference %s): %v", ErrUnconfirmed, ref, err)
}

func (c *Client) send(ctx context.Context, method, path string, body any) (*Confirmation, error) {
	var r struct {
		DealReference string `json:"dealReference"`
	}
	if err := c.do(ctx, method, path, nil, body, &r); err != nil {
		return nil, err
	}
	if r.DealReference == "" {
		return nil, ErrUnconfirmed
	}
	cf, err := c.confirm(ctx, r.DealReference)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(cf.DealStatus, "ACCEPTED") {
		return cf, fmt.Errorf("capital.com rejected the deal: %s %s", cf.DealStatus, cf.Reason)
	}
	return cf, nil
}

// Open places a market order.
func (c *Client) Open(ctx context.Context, o OrderRequest) (*Confirmation, error) {
	return c.send(ctx, http.MethodPost, "/api/v1/positions", o)
}

// Close closes a whole position.
func (c *Client) Close(ctx context.Context, dealID string) (*Confirmation, error) {
	return c.send(ctx, http.MethodDelete, "/api/v1/positions/"+url.PathEscape(dealID), nil)
}

// SetTrailing gives an open position a trailing stop that follows the price
// at distance (price units); the take-profit is kept when given.
func (c *Client) SetTrailing(ctx context.Context, dealID string, distance float64, profit *float64) (*Confirmation, error) {
	body := map[string]any{"guaranteedStop": false, "trailingStop": true, "stopDistance": distance}
	if profit != nil {
		body["profitLevel"] = *profit
	}
	return c.send(ctx, http.MethodPut, "/api/v1/positions/"+url.PathEscape(dealID), body)
}

// UpdateLevels sets the stop and take-profit of an open position. A nil level
// is left out of the request, which removes it on Capital.com.
func (c *Client) UpdateLevels(ctx context.Context, dealID string, stop, profit *float64) (*Confirmation, error) {
	body := map[string]any{"guaranteedStop": false, "trailingStop": false}
	if stop != nil {
		body["stopLevel"] = *stop
	}
	if profit != nil {
		body["profitLevel"] = *profit
	}
	return c.send(ctx, http.MethodPut, "/api/v1/positions/"+url.PathEscape(dealID), body)
}

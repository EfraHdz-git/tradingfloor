package auto

import (
	"context"
	"errors"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type execBroker struct {
	riskBroker
	opens     int
	openErr   error
	appear    bool // on an unconfirmed open, the deal still shows up in positions
	lastOrder capital.OrderRequest
}

func (b *execBroker) Open(ctx context.Context, o capital.OrderRequest) (*capital.Confirmation, error) {
	b.opens++
	b.lastOrder = o
	if b.openErr != nil {
		if b.appear {
			b.positions = append(b.positions, capital.Position{DealID: "D2", Epic: o.Epic, Direction: o.Direction, Size: o.Size, Level: 2650.4})
		}
		return nil, b.openErr
	}
	return &capital.Confirmation{DealID: "D1", DealStatus: "ACCEPTED", Level: 2650.2}, nil
}

func newExec(t *testing.T) (*Executor, *execBroker) {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	b := &execBroker{riskBroker: *newRiskBroker()}
	b.quotes["GOLD"] = &capital.Quote{Epic: "GOLD", Bid: 2649.7, Offer: 2650, MarketStatus: "TRADEABLE"}
	return &Executor{Store: st}, b
}

func order() OpenOrder {
	return OpenOrder{UserID: "u", Key: "open:c1", Epic: "GOLD", Direction: "BUY", Size: 0.17, Stop: 2640, Target: 2670,
		EntryMin: 2648, EntryMax: 2651, MaxSlippage: 0.5}
}

func TestExecutorOpenIsIdempotent(t *testing.T) {
	x, b := newExec(t)
	e, err := x.Open(context.Background(), b, order())
	if err != nil || e.Status != ExecDone || e.DealID != "D1" {
		t.Fatalf("open: %v %+v", err, e)
	}
	if b.lastOrder.StopLevel == nil || *b.lastOrder.StopLevel != 2640 || b.lastOrder.ProfitLevel == nil {
		t.Fatal("stop and target must be attached to the order")
	}
	if e.Slippage < 0.19 || e.Slippage > 0.21 {
		t.Fatalf("slippage %v want 0.2", e.Slippage)
	}
	if _, err := x.Open(context.Background(), b, order()); !errors.Is(err, store.ErrDuplicate) {
		t.Fatalf("second open with the same key must be refused, got %v", err)
	}
	if b.opens != 1 {
		t.Fatalf("broker called %d times", b.opens)
	}
}

func TestExecutorRefusesMovedPriceAndMissingStop(t *testing.T) {
	x, b := newExec(t)
	b.quotes["GOLD"].Offer = 2655
	if _, err := x.Open(context.Background(), b, order()); err == nil || b.opens != 0 {
		t.Fatalf("price outside the range must not be sent: %v", err)
	}
	o := order()
	o.Key, o.Stop = "open:c2", 0
	if _, err := x.Open(context.Background(), b, o); err == nil || b.opens != 0 {
		t.Fatal("an order without a stop must not be sent")
	}
}

func TestExecutorReconcilesUnconfirmedWithoutRetrying(t *testing.T) {
	x, b := newExec(t)
	b.openErr, b.appear = capital.ErrUnconfirmed, true
	e, err := x.Open(context.Background(), b, order())
	if err != nil || e.Status != ExecDone || e.DealID != "D2" {
		t.Fatalf("want reconciled D2, got %v %+v", err, e)
	}
	x2, b2 := newExec(t)
	b2.openErr = capital.ErrUnconfirmed
	e, err = x2.Open(context.Background(), b2, order())
	if err == nil || e.Status != ExecUnknown || b2.opens != 1 {
		t.Fatalf("want unknown after one send, got %v %+v opens=%d", err, e, b2.opens)
	}
}

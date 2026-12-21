package execsvc

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

type fakeBroker struct {
	brokers.Client
	opens, closes, updates int
	unconfirmed            bool
}

func (f *fakeBroker) Quote(ctx context.Context, epic string) (*capital.Quote, error) {
	return &capital.Quote{Epic: epic, Bid: 100, Offer: 100.1, MarketStatus: "TRADEABLE"}, nil
}
func (f *fakeBroker) Positions(ctx context.Context) ([]capital.Position, error) { return nil, nil }
func (f *fakeBroker) Open(ctx context.Context, o capital.OrderRequest) (*capital.Confirmation, error) {
	f.opens++
	if f.unconfirmed {
		return nil, capital.ErrUnconfirmed
	}
	return &capital.Confirmation{DealID: "D1", DealStatus: "ACCEPTED", Level: 100.15, Epic: o.Epic}, nil
}
func (f *fakeBroker) Close(ctx context.Context, id string) (*capital.Confirmation, error) {
	f.closes++
	return &capital.Confirmation{DealID: id, DealStatus: "ACCEPTED", Level: 101}, nil
}
func (f *fakeBroker) UpdateLevels(ctx context.Context, id string, s, p *float64) (*capital.Confirmation, error) {
	f.updates++
	return &capital.Confirmation{DealID: id, DealStatus: "ACCEPTED"}, nil
}

type source struct{ b brokers.Client }

func (s source) For(ctx context.Context, uid string) (brokers.Client, error) { return s.b, nil }

func TestWritesGoThroughTheExecutionService(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	fb := &fakeBroker{}
	srv := httptest.NewServer(Handler(&auto.Executor{Store: st}, source{fb}))
	defer srv.Close()
	c := &Client{URL: srv.URL, HTTP: srv.Client()}

	// Manual (approved) trades: reads stay local, writes go to the service.
	b := Wrap(fb, c, "usr_1")
	cf, err := b.Open(ctx, capital.OrderRequest{Epic: "OIL_CRUDE", Direction: "BUY", Size: 30})
	if err != nil || cf.DealID != "D1" || fb.opens != 1 {
		t.Fatalf("open: %v %+v opens=%d", err, cf, fb.opens)
	}
	if _, err := b.Close(ctx, "D1"); err != nil || fb.closes != 1 {
		t.Fatalf("close: %v", err)
	}
	stop := 99.0
	if _, err := b.UpdateLevels(ctx, "D1", &stop, nil); err != nil || fb.updates != 1 {
		t.Fatalf("update: %v", err)
	}
	xs, _ := st.Executions(ctx, "usr_1", 10)
	if len(xs) != 3 {
		t.Fatalf("every write is recorded, got %d", len(xs))
	}

	// Autopilot orders keep their idempotency key across the hop.
	x := &auto.Executor{Store: st, Remote: c}
	o := auto.OpenOrder{UserID: "usr_1", Key: "round:r1", Epic: "OIL_CRUDE", Direction: "BUY", Size: 30, Stop: 99, Target: 102,
		EntryMin: 99.9, EntryMax: 100.2}
	if _, err := x.Open(ctx, nil, o); err != nil || fb.opens != 2 {
		t.Fatalf("autopilot open: %v", err)
	}
	if _, err := x.Open(ctx, nil, o); !errors.Is(err, store.ErrDuplicate) || fb.opens != 2 {
		t.Fatalf("a repeated key must not trade twice: %v opens=%d", err, fb.opens)
	}

	// An unconfirmed broker outcome comes back as ErrUnconfirmed (never retried blindly).
	fb.unconfirmed = true
	if _, err := b.Open(ctx, capital.OrderRequest{Epic: "OIL_CRUDE", Direction: "BUY", Size: 30}); !errors.Is(err, capital.ErrUnconfirmed) {
		t.Fatalf("want unconfirmed, got %v", err)
	}
}

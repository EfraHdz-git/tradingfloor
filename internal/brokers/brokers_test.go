package brokers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/sealer"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

type fakeClient struct {
	creds capital.Credentials
	base  string
}

func (f *fakeClient) Quote(context.Context, string) (*capital.Quote, error) {
	return &capital.Quote{}, nil
}
func (f *fakeClient) Candles(context.Context, string, string, int) ([]capital.Candle, error) {
	return nil, nil
}
func (f *fakeClient) Positions(context.Context) ([]capital.Position, error) { return nil, nil }
func (f *fakeClient) CandlesRange(context.Context, string, string, time.Time, time.Time) ([]capital.Candle, error) {
	return nil, nil
}
func (f *fakeClient) Transactions(context.Context, time.Time, time.Time) ([]capital.Transaction, error) {
	return nil, nil
}
func (f *fakeClient) Accounts(context.Context) ([]capital.Account, error) {
	if f.creds.Password != "right" {
		return nil, capital.ErrAuth
	}
	return []capital.Account{{Name: "Main", Currency: "MXN"}}, nil
}

func setup(t *testing.T) (*Registry, *store.Store, string, *[]*fakeClient) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	s, _ := sealer.New(sealer.NewMasterKey())
	r := New(st, s, "https://tradingbud.example.com")
	made := &[]*fakeClient{}
	r.newClient = func(base string, c capital.Credentials) Client {
		fc := &fakeClient{creds: c, base: base}
		*made = append(*made, fc)
		return fc
	}
	return r, st, u.ID, made
}

func TestNotConnectedPointsToConnectPage(t *testing.T) {
	r, _, uid, _ := setup(t)
	_, err := r.For(context.Background(), uid)
	var nc *NotConnectedError
	if !errors.As(err, &nc) || nc.URL != "https://tradingbud.example.com/connect" {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "Never ask for API keys") {
		t.Fatal("message should steer the model away from collecting secrets in chat")
	}
}

func TestConnectValidatesEncryptsAndResolves(t *testing.T) {
	r, st, uid, made := setup(t)
	ctx := context.Background()
	if _, err := r.Connect(ctx, uid, "live", capital.Credentials{APIKey: "k", Identifier: "me@x.com", Password: "wrong"}); err == nil {
		t.Fatal("bad credentials were saved")
	}
	if _, err := r.Connect(ctx, uid, "live", capital.Credentials{APIKey: "k", Identifier: "me@x.com", Password: "right"}); err != nil {
		t.Fatal(err)
	}
	acc, _ := st.DefaultBrokerAccount(ctx, uid)
	if strings.Contains(acc.Sealed, "right") || strings.Contains(acc.Sealed, "me@x.com") {
		t.Fatal("credentials stored in clear")
	}
	c, err := r.For(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	fc := c.(*fakeClient)
	if fc.creds.Password != "right" || fc.base != capital.LiveURL {
		t.Fatalf("resolved client: %+v", fc)
	}
	before := len(*made)
	r.For(ctx, uid)
	if len(*made) != before {
		t.Fatal("client not reused (would log in to Capital.com on every call)")
	}
}

func (f *fakeClient) Market(context.Context, string) (*capital.MarketRules, error) { return nil, nil }
func (f *fakeClient) Open(context.Context, capital.OrderRequest) (*capital.Confirmation, error) {
	return nil, nil
}
func (f *fakeClient) Close(context.Context, string) (*capital.Confirmation, error) { return nil, nil }
func (f *fakeClient) UpdateLevels(context.Context, string, *float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

func (f *fakeClient) SetTrailing(context.Context, string, float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

func (f *fakeClient) Preferences(context.Context) (*capital.Preferences, error) {
	return &capital.Preferences{Leverages: map[string]int{"COMMODITIES": 20}}, nil
}

func (f *fakeClient) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}

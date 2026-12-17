package store

import (
	"context"
	"errors"
	"testing"
)

func TestBrokerAccountDefaultAndReplace(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	u := newUser(t, s)
	if _, err := s.DefaultBrokerAccount(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected none, got %v", err)
	}
	a := &BrokerAccount{ID: NewBrokerAccountID(), UserID: u.ID, Broker: "capital.com", Environment: "demo", Sealed: "k1:aaa"}
	if err := s.SaveBrokerAccount(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := &BrokerAccount{ID: NewBrokerAccountID(), UserID: u.ID, Broker: "capital.com", Environment: "live", Sealed: "k1:bbb"}
	if err := s.SaveBrokerAccount(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, err := s.DefaultBrokerAccount(ctx, u.ID)
	if err != nil || got.ID != b.ID || got.Environment != "live" || got.Sealed != "k1:bbb" {
		t.Fatalf("default: %v %+v", err, got)
	}
	if got.Purpose() != "broker:"+u.ID+":"+b.ID {
		t.Fatalf("purpose %q", got.Purpose())
	}
}

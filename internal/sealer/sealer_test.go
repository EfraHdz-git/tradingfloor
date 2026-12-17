package sealer

import (
	"errors"
	"strings"
	"testing"
)

func TestRoundTripAndPurposeBinding(t *testing.T) {
	s, err := New(NewMasterKey())
	if err != nil {
		t.Fatal(err)
	}
	sealed := s.Seal([]byte(`{"api_key":"k"}`), "broker:usr_a:acc_1")
	if strings.Contains(sealed, "api_key") {
		t.Fatal("plaintext visible")
	}
	got, err := s.Open(sealed, "broker:usr_a:acc_1")
	if err != nil || string(got) != `{"api_key":"k"}` {
		t.Fatalf("open: %v %s", err, got)
	}
	if _, err := s.Open(sealed, "broker:usr_b:acc_1"); !errors.Is(err, ErrOpen) {
		t.Fatal("opened for another user")
	}
	if s.Seal([]byte("x"), "p") == s.Seal([]byte("x"), "p") {
		t.Fatal("nonce reuse: identical ciphertexts")
	}
}

func TestRotationKeepsOldValuesReadable(t *testing.T) {
	oldKey, newKey := NewMasterKey(), NewMasterKey()
	old, _ := New(oldKey)
	sealed := old.Seal([]byte("secret"), "p")
	rotated, _ := New(newKey, oldKey)
	if got, err := rotated.Open(sealed, "p"); err != nil || string(got) != "secret" {
		t.Fatalf("old value after rotation: %v", err)
	}
	if strings.HasPrefix(rotated.Seal([]byte("x"), "p"), strings.Split(sealed, ":")[0]+":") {
		t.Fatal("new values should use the new key")
	}
	other, _ := New(NewMasterKey())
	if _, err := other.Open(sealed, "p"); err == nil {
		t.Fatal("opened with an unrelated key")
	}
}

func TestRejectsWeakMasterKey(t *testing.T) {
	if _, err := New("c2hvcnQ="); err == nil {
		t.Fatal("accepted a 5-byte master key")
	}
}

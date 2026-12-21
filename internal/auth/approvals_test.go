package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// softKey is a software passkey for tests.
type softKey struct {
	id    []byte
	key   *ecdsa.PrivateKey
	count uint32
}

func newSoftKey(t *testing.T, f *fixture) *softKey {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
		Curve:         1, XCoord: k.PublicKey.X.FillBytes(make([]byte, 32)), YCoord: k.PublicKey.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	sk := &softKey{id: []byte("test-credential-1"), key: k}
	cred := &webauthn.Credential{ID: sk.id, PublicKey: pub, AttestationType: "none",
		Flags: webauthn.CredentialFlags{UserPresent: true, UserVerified: true}}
	if err := f.store.SaveCredential(context.Background(), f.user.ID, cred); err != nil {
		t.Fatal(err)
	}
	return sk
}

// assert signs the challenge from a begin response, as a browser would.
func (k *softKey) assert(t *testing.T, f *fixture, begin map[string]any) string {
	t.Helper()
	pk := begin["options"].(map[string]any)["publicKey"].(map[string]any)
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": pk["challenge"], "origin": f.base})
	u, _ := url.Parse(f.base)
	rp := sha256.Sum256([]byte(u.Hostname()))
	k.count++
	ad := append(append(rp[:], 0x05), binary.BigEndian.AppendUint32(nil, k.count)...) // UP | UV
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	b, _ := json.Marshal(map[string]any{"id": enc(k.id), "rawId": enc(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": enc(cd), "authenticatorData": enc(ad), "signature": enc(sig),
			"userHandle": enc([]byte(f.user.ID))}})
	return string(b)
}

func (f *fixture) postRaw(t *testing.T, path, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.base)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestApprovalRunsOnceWithPasskey(t *testing.T) {
	f := setup(t)
	key := newSoftKey(t, f)
	runs := 0
	f.auth.SetExecutor(func(_ context.Context, a *store.Approval) (any, error) {
		runs++
		return map[string]string{"message": "done " + a.Action}, nil
	})
	ap, _ := f.store.CreateApproval(context.Background(), f.user.ID, "place_trade", map[string]any{"title": "BUY 1 GOLD"}, time.Minute)

	_, begin := f.postJSON(t, "/api/approvals/"+ap.ID+"/begin", map[string]any{}, nil, f.base)
	resp, out := f.postRaw(t, "/api/approvals/"+ap.ID+"/finish?ceremony="+begin["ceremony"].(string), key.assert(t, f, begin))
	if resp.StatusCode != 200 || out["status"] != "executed" || runs != 1 {
		t.Fatalf("finish: %d %v runs=%d", resp.StatusCode, out, runs)
	}
	got, _ := f.store.Approval(context.Background(), ap.ID)
	if got.Status != "executed" || !strings.Contains(string(got.Result), "done place_trade") {
		t.Fatalf("stored %+v", got)
	}
	// Begin again: no longer pending.
	if resp, _ := f.postJSON(t, "/api/approvals/"+ap.ID+"/begin", map[string]any{}, nil, f.base); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second begin = %d", resp.StatusCode)
	}
	if runs != 1 {
		t.Fatal("executed twice")
	}
}

func TestApprovalChallengeBoundToPayload(t *testing.T) {
	f := setup(t)
	key := newSoftKey(t, f)
	runs := 0
	f.auth.SetExecutor(func(context.Context, *store.Approval) (any, error) { runs++; return nil, nil })
	ctx := context.Background()
	a1, _ := f.store.CreateApproval(ctx, f.user.ID, "close_position", map[string]any{"deal_id": "A"}, time.Minute)
	a2, _ := f.store.CreateApproval(ctx, f.user.ID, "close_position", map[string]any{"deal_id": "B"}, time.Minute)

	// A signature made for a1 can't approve a2.
	_, b1 := f.postJSON(t, "/api/approvals/"+a1.ID+"/begin", map[string]any{}, nil, f.base)
	if resp, _ := f.postRaw(t, "/api/approvals/"+a2.ID+"/finish?ceremony="+b1["ceremony"].(string), key.assert(t, f, b1)); resp.StatusCode == 200 {
		t.Fatal("cross-approval signature accepted")
	}
	// Payload changed after the challenge was issued: refused.
	_, b2 := f.postJSON(t, "/api/approvals/"+a2.ID+"/begin", map[string]any{}, nil, f.base)
	f.store.ExecSQL(context.Background(), `UPDATE approvals SET payload = '{"deal_id":"C"}', payload_digest = ? WHERE id = ?`,
		store.Digest("close_position", []byte(`{"deal_id":"C"}`)), a2.ID)
	if resp, _ := f.postRaw(t, "/api/approvals/"+a2.ID+"/finish?ceremony="+b2["ceremony"].(string), key.assert(t, f, b2)); resp.StatusCode != http.StatusConflict {
		t.Fatalf("tampered payload: %d", resp.StatusCode)
	}
	if runs != 0 {
		t.Fatalf("runs = %d", runs)
	}
}

func TestApprovalFailureAndDeny(t *testing.T) {
	f := setup(t)
	key := newSoftKey(t, f)
	f.auth.SetExecutor(func(context.Context, *store.Approval) (any, error) { return nil, errors.New("market closed") })
	ctx := context.Background()
	ap, _ := f.store.CreateApproval(ctx, f.user.ID, "place_trade", map[string]any{}, time.Minute)
	_, begin := f.postJSON(t, "/api/approvals/"+ap.ID+"/begin", map[string]any{}, nil, f.base)
	_, out := f.postRaw(t, "/api/approvals/"+ap.ID+"/finish?ceremony="+begin["ceremony"].(string), key.assert(t, f, begin))
	if out["status"] != "failed" || !strings.Contains(out["result"].(map[string]any)["message"].(string), "market closed") {
		t.Fatalf("got %v", out)
	}
	d, _ := f.store.CreateApproval(ctx, f.user.ID, "place_trade", map[string]any{}, time.Minute)
	if resp, _ := f.postJSON(t, "/api/approvals/"+d.ID+"/deny", map[string]any{}, nil, f.base); resp.StatusCode != 200 {
		t.Fatal("deny failed")
	}
	if resp, _ := f.postJSON(t, "/api/approvals/"+d.ID+"/begin", map[string]any{}, nil, f.base); resp.StatusCode != http.StatusConflict {
		t.Fatal("denied request can still be approved")
	}
}

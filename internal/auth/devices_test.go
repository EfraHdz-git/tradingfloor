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
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

// register answers a registration begin as a new authenticator would ("none" attestation).
func register(t *testing.T, f *fixture, begin map[string]any, credID []byte) string {
	t.Helper()
	pk := begin["options"].(map[string]any)["publicKey"].(map[string]any)
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cose, _ := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
		Curve:         1, XCoord: k.PublicKey.X.FillBytes(make([]byte, 32)), YCoord: k.PublicKey.Y.FillBytes(make([]byte, 32))})
	u, _ := url.Parse(f.base)
	rp := sha256.Sum256([]byte(u.Hostname()))
	ad := append(rp[:], 0x45) // UP | UV | AT
	ad = binary.BigEndian.AppendUint32(ad, 0)
	ad = append(ad, make([]byte, 16)...) // AAGUID
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(credID)))
	ad = append(ad, credID...)
	ad = append(ad, cose...)
	att, _ := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": pk["challenge"], "origin": f.base})
	enc := base64.RawURLEncoding.EncodeToString
	b, _ := json.Marshal(map[string]any{"id": enc(credID), "rawId": enc(credID), "type": "public-key",
		"response": map[string]any{"clientDataJSON": enc(cd), "attestationObject": enc(att)}})
	return string(b)
}

func TestAddDeviceWithOneTimeCode(t *testing.T) {
	f := setup(t)
	newSoftKey(t, f) // the desktop passkey
	var added string
	f.auth.OnPasskeyAdded(func(_ context.Context, uid, device string) { added = uid + ":" + device })

	// Signed in on the desktop: create a code.
	resp, link := f.postJSON(t, "/api/devices/link", map[string]any{}, f.signedIn(t), f.base)
	code, _ := link["code"].(string)
	if resp.StatusCode != 200 || len(code) != 9 || code[4] != '-' {
		t.Fatalf("link: %d %v", resp.StatusCode, link)
	}
	if qr, _ := link["qr"].([]any); len(qr) < 21 || !strings.Contains(link["link"].(string), "/add-device?code="+code) {
		t.Fatalf("qr: %v", link["link"])
	}
	// Not signed in: no code.
	if resp, _ := f.postJSON(t, "/api/devices/link", map[string]any{}, nil, f.base); resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("code created without a session")
	}
	// On the phone: wrong code refused, right code (any case, no dash) works.
	if resp, _ := f.postJSON(t, "/api/devices/begin", map[string]any{"code": "AAAA-AAAA"}, nil, f.base); resp.StatusCode != http.StatusNotFound {
		t.Fatal("bad code accepted")
	}
	typed := strings.ToLower(strings.ReplaceAll(code, "-", ""))
	_, begin := f.postJSON(t, "/api/devices/begin", map[string]any{"code": typed, "device": "My phone"}, nil, f.base)
	excl := begin["options"].(map[string]any)["publicKey"].(map[string]any)["excludeCredentials"].([]any)
	if len(excl) != 1 {
		t.Fatalf("existing passkey not excluded: %v", excl)
	}
	resp, out := f.postRaw(t, "/api/devices/finish?ceremony="+begin["ceremony"].(string), register(t, f, begin, []byte("phone-cred")))
	if resp.StatusCode != 200 || out["device"] != "My phone" {
		t.Fatalf("finish: %d %v", resp.StatusCode, out)
	}
	if added != f.user.ID+":My phone" {
		t.Fatalf("notification %q", added)
	}
	ps, _ := f.store.Passkeys(context.Background(), f.user.ID)
	if len(ps) != 2 || ps[1].Device != "My phone" {
		t.Fatalf("passkeys %+v", ps)
	}
	// The code works once.
	if resp, _ := f.postJSON(t, "/api/devices/begin", map[string]any{"code": code}, nil, f.base); resp.StatusCode != http.StatusNotFound {
		t.Fatal("code reused")
	}
}

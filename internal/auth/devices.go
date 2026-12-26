package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	qrcode "github.com/skip2/go-qrcode"
)

const deviceCodeTTL = 10 * time.Minute

// OnPasskeyAdded, when set, tells the user a passkey was added (so they would
// notice one they did not add).
func (a *Auth) OnPasskeyAdded(f func(ctx context.Context, userID, device string)) { a.passkeyAdded = f }

func (a *Auth) deviceRoutes(mux *http.ServeMux) {
	// Devices lives in the app now, beside the other sections.
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/devices", http.StatusFound)
	})
	mux.HandleFunc("GET /add-device", a.page)
	mux.HandleFunc("GET /api/devices", a.devicesList)
	mux.HandleFunc("POST /api/devices/link", a.sameOrigin(a.deviceLink))
	mux.HandleFunc("POST /api/devices/begin", a.sameOrigin(a.deviceBegin))
	mux.HandleFunc("POST /api/devices/finish", a.sameOrigin(a.deviceFinish))
}

func (a *Auth) devicesList(w http.ResponseWriter, r *http.Request) {
	u, err := a.SessionUser(r)
	if err != nil {
		fail(w, http.StatusUnauthorized, "not signed in")
		return
	}
	ps, err := a.store.Passkeys(r.Context(), u.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"passkeys": ps})
}

func (a *Auth) deviceLink(w http.ResponseWriter, r *http.Request) {
	u, err := a.SessionUser(r)
	if err != nil {
		fail(w, http.StatusUnauthorized, "not signed in")
		return
	}
	code, exp, err := a.store.CreateDeviceLink(r.Context(), u.ID, deviceCodeTTL)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = a.store.Audit(r.Context(), u.ID, "user:"+u.ID, "device_link.created", nil)
	// While the site moves to a new address, a new device's passkey is made
	// on the new one (a passkey belongs to a single address).
	base := a.url
	if a.moveTo != "" {
		base = a.moveTo
	}
	link := base + "/add-device?code=" + url.QueryEscape(code)
	qr, err := qrcode.New(link, qrcode.Medium)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Rows of 0/1 for the page to draw on a canvas (no outside scripts or images).
	var rows []string
	for _, row := range qr.Bitmap() {
		var b strings.Builder
		for _, on := range row {
			if on {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		rows = append(rows, b.String())
	}
	writeJSON(w, map[string]any{"code": code, "expires_at": exp, "url": base + "/add-device", "link": link, "qr": rows})
}

func (a *Auth) deviceBegin(w http.ResponseWriter, r *http.Request) {
	if !a.limit.allow("device:"+clientIP(r), 10) {
		fail(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	var in struct{ Code, Device string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Code) == "" {
		fail(w, http.StatusBadRequest, "enter the code shown on your other device")
		return
	}
	uid, err := a.store.DeviceLinkUser(r.Context(), in.Code)
	if err != nil {
		fail(w, http.StatusNotFound, "this code is invalid, expired or already used; create a new one on your other device")
		return
	}
	user, err := a.store.WAUser(r.Context(), uid)
	if err != nil {
		fail(w, http.StatusForbidden, "user not active")
		return
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range user.WebAuthnCredentials() {
		exclude = append(exclude, c.Descriptor())
	}
	creation, session, err := a.waFor(r).BeginRegistration(user,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(exclude),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	device := strings.TrimSpace(in.Device)
	if len(device) > 40 {
		device = device[:40]
	}
	id := a.cer.put(&ceremony{session: *session, purpose: "device", userID: uid, invite: in.Code, name: device})
	writeJSON(w, map[string]any{"ceremony": id, "options": creation})
}

func (a *Auth) deviceFinish(w http.ResponseWriter, r *http.Request) {
	cer, ok := a.cer.take(r.URL.Query().Get("ceremony"), "device")
	if !ok {
		fail(w, http.StatusBadRequest, "this attempt expired; enter the code again")
		return
	}
	ctx := r.Context()
	user, err := a.store.WAUser(ctx, cer.userID)
	if err != nil {
		fail(w, http.StatusForbidden, "user not active")
		return
	}
	cred, err := a.waFor(r).FinishRegistration(user, cer.session, r)
	if err != nil {
		fail(w, http.StatusBadRequest, "the passkey could not be verified")
		return
	}
	if err := a.store.UseDeviceLink(ctx, cer.invite, cer.userID); err != nil {
		fail(w, http.StatusNotFound, "this code was already used or expired; create a new one")
		return
	}
	if err := a.store.SaveCredential(ctx, cer.userID, cred); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	device := cer.name
	if device == "" {
		device = "another device"
	}
	_ = a.store.SetPasskeyDevice(ctx, cer.userID, base64.RawURLEncoding.EncodeToString(cred.ID), device)
	_ = a.store.Audit(ctx, cer.userID, "user:"+cer.userID, "passkey.added", map[string]string{"device": device})
	if a.passkeyAdded != nil {
		a.passkeyAdded(ctx, cer.userID, device)
	}
	if err := a.startSession(ctx, w, cer.userID); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"name": user.DisplayName, "device": device})
}

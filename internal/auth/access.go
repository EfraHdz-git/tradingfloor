package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// OnAccessRequested, when set, tells the owners about a new request.
func (a *Auth) OnAccessRequested(f func(ctx context.Context, r store.AccessRequest)) {
	a.accessRequested = f
}

func (a *Auth) accessRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /request-access", a.page)
	mux.HandleFunc("POST /api/access/begin", a.sameOrigin(a.accessBegin))
	mux.HandleFunc("POST /api/access/finish", a.sameOrigin(a.accessFinish))
}

type accessIn struct {
	Name, Email, Note string
	Website           string // hidden field: bots fill it, people don't
}

func (a *Auth) accessBegin(w http.ResponseWriter, r *http.Request) {
	if !a.limit.allow("access:"+clientIP(r), 5) {
		fail(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	var in accessIn
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	if in.Website != "" {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	in.Name, in.Email, in.Note = strings.TrimSpace(in.Name), strings.TrimSpace(in.Email), strings.TrimSpace(in.Note)
	if in.Name == "" || len(in.Name) > 60 {
		fail(w, http.StatusBadRequest, "enter your name (up to 60 characters)")
		return
	}
	if addr, err := mail.ParseAddress(in.Email); err != nil || addr.Address != in.Email || len(in.Email) > 120 {
		fail(w, http.StatusBadRequest, "enter a valid email address")
		return
	}
	if len(in.Note) > 300 {
		in.Note = in.Note[:300]
	}
	u := store.NewWAUser(store.NewID("usr"), in.Name)
	creation, session, err := a.waFor(r).BeginRegistration(u,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	extra, _ := json.Marshal(in)
	id := a.cer.put(&ceremony{session: *session, purpose: "access", userID: u.ID, name: in.Name, invite: string(extra)})
	writeJSON(w, map[string]any{"ceremony": id, "options": creation})
}

func (a *Auth) accessFinish(w http.ResponseWriter, r *http.Request) {
	cer, ok := a.cer.take(r.URL.Query().Get("ceremony"), "access")
	if !ok {
		fail(w, http.StatusBadRequest, "this request expired; try again")
		return
	}
	cred, err := a.waFor(r).FinishRegistration(store.NewWAUser(cer.userID, cer.name), cer.session, r)
	if err != nil {
		fail(w, http.StatusBadRequest, "the passkey could not be verified")
		return
	}
	var in accessIn
	_ = json.Unmarshal([]byte(cer.invite), &in)
	ctx := r.Context()
	if err := a.store.RequestAccess(ctx, cer.userID, in.Name, in.Email, in.Note); err != nil {
		if errors.Is(err, store.ErrTooManyRequests) {
			fail(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := a.store.SaveCredential(ctx, cer.userID, cred); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = a.store.Audit(ctx, cer.userID, "user:"+cer.userID, "access.requested", map[string]string{"name": in.Name, "email": in.Email})
	if a.accessRequested != nil {
		req, err := a.store.AccessRequestFor(ctx, cer.userID)
		if err == nil {
			a.accessRequested(ctx, *req)
		}
	}
	if err := a.startSession(ctx, w, cer.userID); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"name": in.Name, "status": "pending"})
}

// MemberOnly wraps a session lookup so pending accounts are refused.
func (a *Auth) MemberOnly(r *http.Request) (*store.User, error) {
	u, err := a.SessionUser(r)
	if err != nil {
		return nil, err
	}
	if st, err := a.store.AccessStatus(r.Context(), u.ID); err != nil || st != "member" {
		return nil, errors.New("your access request is waiting for approval")
	}
	return u, nil
}

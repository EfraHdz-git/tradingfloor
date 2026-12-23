package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/EfraHdz-git/tradingbud/internal/health"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Executor runs an approved action and returns what to show the user.
type Executor func(ctx context.Context, a *store.Approval) (any, error)

// SetExecutor connects approvals to the trading service.
func (a *Auth) SetExecutor(e Executor) { a.exec = e }

func (a *Auth) approvalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /approve/{id}", a.page)
	mux.HandleFunc("GET /claude", a.page)
	mux.HandleFunc("GET /api/approvals/{id}", a.approvalView)
	mux.HandleFunc("POST /api/approvals/{id}/begin", a.sameOrigin(a.approvalBegin))
	mux.HandleFunc("POST /api/approvals/{id}/finish", a.sameOrigin(a.approvalFinish))
	mux.HandleFunc("POST /api/approvals/{id}/deny", a.sameOrigin(a.approvalDeny))
}

// binding ties a passkey challenge to one approval and its exact payload.
func binding(ap *store.Approval) []byte {
	sum := sha256.Sum256([]byte("tradingbud-approval-v1\x00" + ap.ID + "\x00" + ap.Digest))
	return sum[:]
}

func (a *Auth) approvalView(w http.ResponseWriter, r *http.Request) {
	ap, err := a.store.Approval(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "request not found")
		return
	}
	writeJSON(w, ap)
}

func (a *Auth) approvalBegin(w http.ResponseWriter, r *http.Request) {
	if !a.limit.allow("approve:"+clientIP(r), 30) {
		fail(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	ap, err := a.store.Approval(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "request not found")
		return
	}
	if ap.Status != "pending" {
		fail(w, http.StatusConflict, "this request is "+ap.Status)
		return
	}
	user, err := a.store.WAUser(r.Context(), ap.UserID)
	if err != nil {
		fail(w, http.StatusForbidden, "user not active")
		return
	}
	// Challenge = 16 random bytes + hash(approval id, payload digest).
	challenge := make([]byte, 16, 48)
	_, _ = rand.Read(challenge)
	challenge = append(challenge, binding(ap)...)
	assertion, session, err := a.waFor(r).BeginLogin(user, webauthn.WithChallenge(challenge),
		webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	id := a.cer.put(&ceremony{session: *session, purpose: "approve:" + ap.ID, userID: ap.UserID})
	writeJSON(w, map[string]any{"ceremony": id, "options": assertion})
}

func (a *Auth) approvalFinish(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cer, ok := a.cer.take(r.URL.Query().Get("ceremony"), "approve:"+id)
	if !ok {
		fail(w, http.StatusBadRequest, "this approval attempt expired; try again")
		return
	}
	user, err := a.store.WAUser(r.Context(), cer.userID)
	if err != nil {
		fail(w, http.StatusForbidden, "user not active")
		return
	}
	cred, err := a.waFor(r).FinishLogin(user, cer.session, r)
	if err != nil {
		a.log.Warn("approval passkey check failed", "approval", id, "err", err)
		fail(w, http.StatusUnauthorized, "passkey check failed")
		return
	}
	_ = a.store.SaveCredential(r.Context(), user.ID, cred)

	ap, err := a.store.Approval(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "request not found")
		return
	}
	ch, err := base64.RawURLEncoding.DecodeString(cer.session.Challenge)
	if err != nil || len(ch) != 48 || !bytes.Equal(ch[16:], binding(ap)) {
		fail(w, http.StatusConflict, "the request changed after it was shown; nothing was done")
		return
	}
	if a.exec == nil {
		fail(w, http.StatusServiceUnavailable, "trading is not available")
		return
	}
	claimed, err := a.store.ClaimApproval(r.Context(), id, cer.userID)
	if err != nil {
		if errors.Is(err, store.ErrApprovalClosed) {
			fail(w, http.StatusConflict, "this request is no longer pending (expired, rejected or already done)")
			return
		}
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Run detached from the browser request so a closed tab can't cut a trade short.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	result, err := a.exec(ctx, claimed)
	status := "executed"
	if err != nil {
		status = "failed"
		result = mergeError(result, err)
		a.log.Warn("approval failed", "approval", id, "action", claimed.Action, "err", err)
	}
	health.Default.Approval(err == nil)
	_ = a.store.FinishApproval(ctx, id, status, result)
	_ = a.store.Audit(ctx, cer.userID, "passkey", "approval."+status, map[string]any{"id": id, "action": claimed.Action, "result": result})
	writeJSON(w, map[string]any{"status": status, "result": result})
}

// mergeError adds the error to a result object.
func mergeError(result any, err error) any {
	m := map[string]any{}
	if result != nil {
		if b, e := json.Marshal(result); e == nil {
			_ = json.Unmarshal(b, &m)
		}
	}
	m["error"] = err.Error()
	if _, ok := m["message"]; !ok || m["message"] == "" {
		m["message"] = "Not done: " + err.Error()
	}
	return m
}

func (a *Auth) approvalDeny(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ap, err := a.store.Approval(r.Context(), id)
	if err != nil {
		fail(w, http.StatusNotFound, "request not found")
		return
	}
	if err := a.store.DenyApproval(r.Context(), id); err != nil {
		fail(w, http.StatusConflict, "this request is no longer pending")
		return
	}
	_ = a.store.Audit(r.Context(), ap.UserID, "user", "approval.denied", map[string]string{"id": id, "action": ap.Action})
	writeJSON(w, map[string]string{"status": "denied"})
}

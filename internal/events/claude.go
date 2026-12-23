package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// ErrNoRoutine means the user has not connected a Claude routine.
var ErrNoRoutine = errors.New("no Claude routine connected")

type routineSetting struct {
	RoutineID   string `json:"routine_id"`
	SealedToken string `json:"token_sealed"`
}

var routineIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{4,100}$`)

// SetRoutine stores (or, with empty values, clears) the user's Claude routine.
// The token is sealed in the database.
func (h *Hub) SetRoutine(ctx context.Context, userID, routineID, token string) error {
	if routineID == "" && token == "" {
		return h.store.PutSetting(ctx, userID, "claude_routine", routineSetting{})
	}
	if !routineIDPattern.MatchString(routineID) || len(token) < 10 || len(token) > 2000 || strings.ContainsAny(token, " \r\n") {
		return errors.New("enter the routine id and the token exactly as the routine page shows them")
	}
	sealed := h.sealer.Seal([]byte(token), routinePurpose+userID)
	return h.store.PutSetting(ctx, userID, "claude_routine", routineSetting{RoutineID: routineID, SealedToken: sealed})
}

func (h *Hub) routine(ctx context.Context, userID string) (id, token string, err error) {
	var rs routineSetting
	if ok, err := h.store.Setting(ctx, userID, "claude_routine", &rs); err != nil || !ok || rs.RoutineID == "" {
		return "", "", ErrNoRoutine
	}
	plain, err := h.sealer.Open(rs.SealedToken, routinePurpose+userID)
	if err != nil {
		return "", "", errors.New("the stored routine token can't be decrypted; connect the routine again")
	}
	return rs.RoutineID, string(plain), nil
}

// FireRoutine sends text to the user's Claude routine.
func (h *Hub) FireRoutine(ctx context.Context, userID, text string) error {
	routine, token, err := h.routine(ctx, userID)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"text": text})
	r, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(h.ClaudeAPI, "/")+"/v1/claude_code/routines/"+routine+"/fire", bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	// As in the routine page's example request (the endpoint is experimental).
	r.Header.Set("anthropic-version", "2023-06-01")
	r.Header.Set("anthropic-beta", "experimental-cc-routine-2026-04-01")
	r.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(res.Body, 512))
		switch res.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("claude rejected the token: check the routine id and token, or create a new token on the routine page")
		case http.StatusNotFound:
			return errors.New("claude does not know that routine id: copy it again from the routine page")
		}
		return fmt.Errorf("claude did not accept the update (HTTP %d)", res.StatusCode)
	}
	return nil
}

// SessionUser resolves the signed-in browser user.
type SessionUser func(*http.Request) (*store.User, error)

// Routes adds the Claude routine settings API.
func (h *Hub) Routes(mux *http.ServeMux, session SessionUser, sameOrigin func(http.HandlerFunc) http.HandlerFunc) {
	user := func(w http.ResponseWriter, r *http.Request) *store.User {
		u, err := session(r)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
			return nil
		}
		return u
	}
	mux.HandleFunc("GET /api/claude-routine", func(w http.ResponseWriter, r *http.Request) {
		u := user(w, r)
		if u == nil {
			return
		}
		id, _, err := h.routine(r.Context(), u.ID)
		subs, _ := h.store.Subscriptions(r.Context(), u.ID)
		writeJSON(w, http.StatusOK, map[string]any{"connected": err == nil, "routine_id": id, "chatgpt_subscriptions": len(subs)})
	})
	mux.HandleFunc("POST /api/claude-routine", sameOrigin(func(w http.ResponseWriter, r *http.Request) {
		u := user(w, r)
		if u == nil {
			return
		}
		var in struct {
			RoutineID string `json:"routine_id"`
			Token     string `json:"token"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		in.RoutineID, in.Token = strings.TrimSpace(in.RoutineID), strings.TrimSpace(in.Token)
		if err := h.SetRoutine(r.Context(), u.ID, in.RoutineID, in.Token); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if in.RoutineID == "" {
			_ = h.store.Audit(r.Context(), u.ID, "user", "claude_routine.cleared", nil)
			writeJSON(w, http.StatusOK, map[string]any{"connected": false})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if err := h.FireRoutine(ctx, u.ID, "TradingFloor test: your Claude routine is connected. Trading updates "+
			"(positions closed, take-profits, alerts) will arrive here."); err != nil {
			_ = h.SetRoutine(r.Context(), u.ID, "", "")
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		_ = h.store.Audit(r.Context(), u.ID, "user", "claude_routine.connected", map[string]string{"routine": in.RoutineID})
		writeJSON(w, http.StatusOK, map[string]any{"connected": true})
	}))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

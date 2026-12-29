package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Candidate is one trade idea moving through the autopilot state machine.
type Candidate struct {
	ID         string     `json:"id"`
	UserID     string     `json:"-"`
	Source     string     `json:"source"`
	Epic       string     `json:"epic"`
	Direction  string     `json:"direction"`
	Strategy   string     `json:"strategy"`
	EntryMin   float64    `json:"entry_min"`
	EntryMax   float64    `json:"entry_max"`
	Stop       float64    `json:"stop"`
	Target     float64    `json:"target"`
	Rationale  string     `json:"rationale"`
	Status     string     `json:"status"`
	Reviews    int        `json:"reviews"`
	MaxReviews int        `json:"max_reviews"`
	NextAt     *time.Time `json:"next_at,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastReason string     `json:"last_reason,omitempty"`
	Size       *float64   `json:"size,omitempty"`
	DealID     string     `json:"deal_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	Version    int        `json:"-"`
	RoundID    string     `json:"round_id,omitempty"`
	ProposalID string     `json:"proposal_id,omitempty"`
	Team       string     `json:"team,omitempty"`
	MaxHoldMin int        `json:"max_hold_minutes,omitempty"`
	History    []Event    `json:"history"`
	// Trigger is an entry order's condition (nil: the price inside the
	// entry range is enough).
	Trigger *EntryTrigger `json:"trigger,omitempty"`
}

// EntryTrigger is what must happen before an entry order goes out, besides
// the price being inside its entry range.
type EntryTrigger struct {
	Kind      string  `json:"kind"`                // "price" or "candle_close"
	Timeframe string  `json:"timeframe,omitempty"` // 5m, 15m or 1h (candle_close)
	Side      string  `json:"side,omitempty"`      // above or below (candle_close)
	Level     float64 `json:"level,omitempty"`     // the close must be beyond it (candle_close)
}

func triggerJSON(t *EntryTrigger) string {
	if t == nil {
		return ""
	}
	b, _ := json.Marshal(t)
	return string(b)
}

// Event is one candidate state change or review.
type Event struct {
	At     time.Time `json:"at"`
	Status string    `json:"status"`
	Note   string    `json:"note,omitempty"`
}

// Log appends a state change.
func (c *Candidate) Log(at time.Time, status, note string) {
	c.Status = status
	c.LastReason = note
	c.History = append(c.History, Event{At: at.UTC(), Status: status, Note: note})
	if len(c.History) > 50 {
		c.History = c.History[len(c.History)-50:]
	}
}

var ErrConflict = errors.New("changed by someone else; reload")

func (s *Store) CreateCandidate(ctx context.Context, c *Candidate) error {
	now := s.now()
	if c.ID == "" {
		c.ID = NewID("tc")
	}
	c.CreatedAt, c.UpdatedAt, c.Version = now.UTC(), now.UTC(), 1
	if len(c.History) == 0 {
		c.History = []Event{{At: now.UTC(), Status: c.Status, Note: c.LastReason}}
	}
	h, _ := json.Marshal(c.History)
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO candidates (id, user_id, source, epic, direction, strategy, entry_min, entry_max,
		stop, target, rationale, status, reviews, max_reviews, next_at, expires_at, last_reason, created_at, updated_at, version,
		round_id, proposal_id, team, max_hold_min, history, size, entry_trigger)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.UserID, c.Source, c.Epic, c.Direction, c.Strategy, c.EntryMin, c.EntryMax, c.Stop, c.Target, c.Rationale,
			c.Status, c.Reviews, c.MaxReviews, unix(c.NextAt), c.ExpiresAt.Unix(), c.LastReason, now.Unix(), now.Unix(),
			c.RoundID, c.ProposalID, c.Team, c.MaxHoldMin, string(h), c.Size, triggerJSON(c.Trigger)); err != nil {
			return err
		}
		return s.emit(ctx, t, EvCandidateCreated, c.ID, c.UserID, map[string]any{"source": c.Source, "epic": c.Epic,
			"direction": c.Direction, "status": c.Status, "round_id": c.RoundID, "team": c.Team})
	})
	return err
}

// UpdateCandidate saves c if nobody changed it since it was read (version check).
func (s *Store) UpdateCandidate(ctx context.Context, c *Candidate) error {
	now := s.now()
	h, _ := json.Marshal(c.History)
	var res sql.Result
	err := s.inTx(ctx, func(t *tx) error {
		var err error
		res, err = t.ExecContext(ctx, `UPDATE candidates SET entry_min = ?, entry_max = ?, stop = ?, target = ?, status = ?,
		reviews = ?, next_at = ?, expires_at = ?, last_reason = ?, size = ?, deal_id = ?, updated_at = ?, version = version + 1,
		round_id = ?, proposal_id = ?, team = ?, max_hold_min = ?, history = ?, rationale = ?, entry_trigger = ?
		WHERE id = ? AND version = ?`,
			c.EntryMin, c.EntryMax, c.Stop, c.Target, c.Status, c.Reviews, unix(c.NextAt), c.ExpiresAt.Unix(), c.LastReason,
			c.Size, nullable(c.DealID), now.Unix(), c.RoundID, c.ProposalID, c.Team, c.MaxHoldMin, string(h), c.Rationale,
			triggerJSON(c.Trigger), c.ID, c.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrConflict
		}
		typ := map[string]string{"under_review": EvCandidateReview, "open": EvCandidateConfirmed,
			"invalidated": EvCandidateInvalidated, "expired": EvCandidateExpired}[c.Status]
		if typ == "" {
			typ = EvCandidateUpdated
		}
		return s.emit(ctx, t, typ, c.ID, c.UserID, map[string]any{"status": c.Status, "epic": c.Epic, "reason": c.LastReason,
			"round_id": c.RoundID, "team": c.Team, "reviews": c.Reviews})
	})
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	c.Version++
	c.UpdatedAt = now.UTC()
	return nil
}

func scanCandidate(rs interface{ Scan(...any) error }) (*Candidate, error) {
	var c Candidate
	var next sql.NullInt64
	var size sql.NullFloat64
	var deal sql.NullString
	var exp, created, updated int64
	var hist, trig string
	if err := rs.Scan(&c.ID, &c.UserID, &c.Source, &c.Epic, &c.Direction, &c.Strategy, &c.EntryMin, &c.EntryMax, &c.Stop,
		&c.Target, &c.Rationale, &c.Status, &c.Reviews, &c.MaxReviews, &next, &exp, &c.LastReason, &size, &deal, &created,
		&updated, &c.Version, &c.RoundID, &c.ProposalID, &c.Team, &c.MaxHoldMin, &hist, &trig); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(hist), &c.History)
	if trig != "" {
		var t EntryTrigger
		if json.Unmarshal([]byte(trig), &t) == nil {
			c.Trigger = &t
		}
	}
	if next.Valid {
		t := time.Unix(next.Int64, 0).UTC()
		c.NextAt = &t
	}
	if size.Valid {
		c.Size = &size.Float64
	}
	c.DealID = deal.String
	c.ExpiresAt, c.CreatedAt, c.UpdatedAt = time.Unix(exp, 0).UTC(), time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return &c, nil
}

const candidateCols = `id, user_id, source, epic, direction, strategy, entry_min, entry_max, stop, target, rationale, status,
	reviews, max_reviews, next_at, expires_at, last_reason, size, deal_id, created_at, updated_at, version, round_id, proposal_id,
	team, max_hold_min, history, entry_trigger`

func (s *Store) Candidate(ctx context.Context, id string) (*Candidate, error) {
	c, err := scanCandidate(s.db.QueryRowContext(ctx, `SELECT `+candidateCols+` FROM candidates WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// Candidates lists a user's candidates; statuses empty means all. Newest first.
func (s *Store) Candidates(ctx context.Context, userID string, statuses []string, limit int) ([]*Candidate, error) {
	q := `SELECT ` + candidateCols + ` FROM candidates WHERE user_id = ?`
	args := []any{userID}
	if len(statuses) > 0 {
		q += ` AND status IN (?` + repeat(",?", len(statuses)-1) + `)`
		for _, st := range statuses {
			args = append(args, st)
		}
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Candidate
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

// AgentDecision is one model call (for audit, cost and evaluation).
type AgentDecision struct {
	ID            string    `json:"id"`
	UserID        string    `json:"-"`
	CandidateID   string    `json:"candidate_id,omitempty"`
	Agent         string    `json:"agent"`
	Epic          string    `json:"epic,omitempty"`
	Provider      string    `json:"provider"`
	Model         string    `json:"model"`
	PromptVersion string    `json:"prompt_version"`
	Verdict       string    `json:"verdict,omitempty"`
	Output        any       `json:"output,omitempty"`
	InTokens      int       `json:"in_tokens"`
	OutTokens     int       `json:"out_tokens"`
	CostUSD       float64   `json:"cost_usd"`
	LatencyMs     int64     `json:"latency_ms"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	Team          string    `json:"team,omitempty"`
	Role          string    `json:"role,omitempty"`
	Effort        string    `json:"effort,omitempty"`
	CachedTokens  int       `json:"cached_tokens"`
	ReasonTokens  int       `json:"reasoning_tokens"`
	SchemaStatus  string    `json:"schema_status,omitempty"` // PASS, FAIL or empty when not reached
	ArmorInMs     int64     `json:"armor_input_ms"`
	ArmorOutMs    int64     `json:"armor_output_ms"`
	ArmorCostUSD  float64   `json:"armor_cost_usd"`
	Security      string    `json:"security_verdict,omitempty"`
	Retries       int       `json:"retries"`
	FallbackUsed  bool      `json:"fallback_used"`
	PrimaryModel  string    `json:"primary_model,omitempty"`
}

func (s *Store) SaveDecision(ctx context.Context, d *AgentDecision) error {
	if d.ID == "" {
		d.ID = NewID("dec")
	}
	d.CreatedAt = s.now().UTC()
	out, _ := json.Marshal(d.Output)
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO agent_decisions (id, user_id, candidate_id, agent, epic, provider, model,
		prompt_version, verdict, output, in_tokens, out_tokens, cost_usd, latency_ms, status, error, created_at, team, role, effort,
		cached_tokens, reasoning_tokens, schema_status, armor_in_ms, armor_out_ms, armor_cost_usd, security_verdict, retries,
		fallback_used, primary_model)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.UserID, nullable(d.CandidateID), d.Agent, d.Epic, d.Provider, d.Model, d.PromptVersion, d.Verdict, string(out),
			d.InTokens, d.OutTokens, d.CostUSD, d.LatencyMs, d.Status, d.Error, d.CreatedAt.Unix(), d.Team, d.Role, d.Effort,
			d.CachedTokens, d.ReasonTokens, d.SchemaStatus, d.ArmorInMs, d.ArmorOutMs, d.ArmorCostUSD, d.Security, d.Retries,
			d.FallbackUsed, d.PrimaryModel); err != nil {
			return err
		}
		return s.emit(ctx, t, EvModelInvocation, d.ID, d.UserID, map[string]any{"round_id": d.CandidateID, "team": d.Team,
			"role": d.Role, "provider": d.Provider, "model": d.Model, "effort": d.Effort, "status": d.Status,
			"cost_usd": d.CostUSD, "latency_ms": d.LatencyMs, "security": d.Security})
	})
	return err
}

// Decisions lists model calls since t, newest first.
func (s *Store) Decisions(ctx context.Context, userID string, since time.Time, limit int) ([]AgentDecision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(candidate_id, ''), agent, epic, provider, model, prompt_version,
		verdict, output, in_tokens, out_tokens, cost_usd, latency_ms, status, error, created_at, team, role, effort,
		cached_tokens, reasoning_tokens, schema_status FROM agent_decisions
		WHERE (? = '' OR user_id = ?) AND created_at >= ? ORDER BY created_at DESC LIMIT ?`, userID, userID, since.Unix(), limit)
	if err != nil {
		return nil, err
	}
	return scanDecisions(rows)
}

// RoundDecisions lists one round's model calls, oldest first (the round's
// time span bounds the scan to the time index).
func (s *Store) RoundDecisions(ctx context.Context, userID, roundID string, from, to time.Time) ([]AgentDecision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(candidate_id, ''), agent, epic, provider, model, prompt_version,
		verdict, output, in_tokens, out_tokens, cost_usd, latency_ms, status, error, created_at, team, role, effort,
		cached_tokens, reasoning_tokens, schema_status FROM agent_decisions
		WHERE user_id = ? AND created_at >= ? AND created_at <= ? AND candidate_id = ? ORDER BY created_at, id`,
		userID, from.Unix(), to.Unix(), roundID)
	if err != nil {
		return nil, err
	}
	return scanDecisions(rows)
}

func scanDecisions(rows *sql.Rows) ([]AgentDecision, error) {
	defer rows.Close()
	var out []AgentDecision
	for rows.Next() {
		var d AgentDecision
		var o string
		var created int64
		if err := rows.Scan(&d.ID, &d.CandidateID, &d.Agent, &d.Epic, &d.Provider, &d.Model, &d.PromptVersion, &d.Verdict, &o,
			&d.InTokens, &d.OutTokens, &d.CostUSD, &d.LatencyMs, &d.Status, &d.Error, &created, &d.Team, &d.Role, &d.Effort,
			&d.CachedTokens, &d.ReasonTokens, &d.SchemaStatus); err != nil {
			return nil, err
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(o), &m)
		d.Output, d.CreatedAt = m, time.Unix(created, 0).UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// AICost is the model spend since t.
func (s *Store) AICost(ctx context.Context, userID string, since time.Time) (float64, int, error) {
	var c sql.NullFloat64
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT SUM(cost_usd), COUNT(*) FROM agent_decisions WHERE user_id = ? AND created_at >= ?`,
		userID, since.Unix()).Scan(&c, &n)
	return c.Float64, n, err
}

// Execution is one broker operation by the execution service.
type Execution struct {
	ID             string    `json:"id"`
	Key            string    `json:"idempotency_key"`
	UserID         string    `json:"-"`
	CandidateID    string    `json:"candidate_id,omitempty"`
	Action         string    `json:"action"`
	Epic           string    `json:"epic"`
	Request        any       `json:"request"`
	Status         string    `json:"status"`
	DealID         string    `json:"deal_id,omitempty"`
	RequestedPrice float64   `json:"requested_price,omitempty"`
	ExecutedPrice  float64   `json:"executed_price,omitempty"`
	Slippage       float64   `json:"slippage,omitempty"`
	BrokerMs       int64     `json:"broker_ms,omitempty"`
	Error          string    `json:"error,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	// Confirmation is the broker's answer (returned to the caller, not stored).
	Confirmation any `json:"confirmation,omitempty"`
}

var ErrDuplicate = errors.New("this operation was already requested")

// StartExecution records an operation before it is sent; the unique
// idempotency key makes a second attempt fail instead of trading twice.
func (s *Store) StartExecution(ctx context.Context, e *Execution) error {
	now := s.now()
	e.ID, e.Status, e.CreatedAt, e.UpdatedAt = NewID("exec"), "sending", now.UTC(), now.UTC()
	req, _ := json.Marshal(e.Request)
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO executions (id, idempotency_key, user_id, candidate_id, action, epic, request,
		status, requested_price, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'sending', ?, ?, ?)`,
			e.ID, e.Key, e.UserID, nullable(e.CandidateID), e.Action, e.Epic, string(req), e.RequestedPrice, now.Unix(), now.Unix()); err != nil {
			return err
		}
		return s.emit(ctx, t, EvExecutionStarted, e.ID, e.UserID, map[string]any{"key": e.Key, "action": e.Action, "epic": e.Epic})
	})
	if err != nil && isUnique(err) {
		return ErrDuplicate
	}
	return err
}

func isUnique(err error) bool {
	return err != nil && (contains(err.Error(), "UNIQUE") || contains(err.Error(), "constraint"))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func (s *Store) FinishExecution(ctx context.Context, e *Execution) error {
	e.UpdatedAt = s.now().UTC()
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `UPDATE executions SET status = ?, deal_id = ?, executed_price = ?, slippage = ?, broker_ms = ?,
		error = ?, updated_at = ? WHERE id = ?`, e.Status, nullable(e.DealID), e.ExecutedPrice, e.Slippage, e.BrokerMs, e.Error,
			e.UpdatedAt.Unix(), e.ID); err != nil {
			return err
		}
		typ := map[string]string{"done": EvExecutionCompleted, "failed": EvExecutionFailed, "unknown": EvExecutionReconcile}[e.Status]
		if typ == "" {
			typ = EvExecutionCompleted
		}
		return s.emit(ctx, t, typ, e.ID, e.UserID, map[string]any{"key": e.Key, "action": e.Action, "epic": e.Epic,
			"status": e.Status, "deal_id": e.DealID, "slippage": e.Slippage, "broker_ms": e.BrokerMs, "error": e.Error})
	})
	return err
}

// Executions lists recent broker operations, newest first.
func (s *Store) Executions(ctx context.Context, userID string, limit int) ([]Execution, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, idempotency_key, COALESCE(candidate_id, ''), action, epic, request, status,
		COALESCE(deal_id, ''), COALESCE(requested_price, 0), COALESCE(executed_price, 0), COALESCE(slippage, 0),
		COALESCE(broker_ms, 0), error, created_at, updated_at FROM executions WHERE user_id = ? ORDER BY created_at DESC LIMIT ?`,
		userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Execution
	for rows.Next() {
		var e Execution
		var req string
		var c, u int64
		if err := rows.Scan(&e.ID, &e.Key, &e.CandidateID, &e.Action, &e.Epic, &req, &e.Status, &e.DealID, &e.RequestedPrice,
			&e.ExecutedPrice, &e.Slippage, &e.BrokerMs, &e.Error, &c, &u); err != nil {
			return nil, err
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(req), &m)
		e.Request, e.CreatedAt, e.UpdatedAt = m, time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// DueCandidates are candidates of any user waiting for price or review whose
// next check time has come (or that have expired).
func (s *Store) DueCandidates(ctx context.Context, now time.Time, limit int) ([]*Candidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+candidateCols+` FROM candidates WHERE status IN ('waiting_for_price', 'under_review')
		AND (next_at IS NULL OR next_at <= ? OR expires_at <= ?) ORDER BY next_at LIMIT ?`, now.Unix(), now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Candidate
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

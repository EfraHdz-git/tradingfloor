package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Round is one market looked at by every team on the same snapshot.
type Round struct {
	ID           string            `json:"id"`
	UserID       string            `json:"-"`
	Season       int               `json:"season"`
	Epic         string            `json:"epic"`
	Trigger      string            `json:"trigger"`
	Status       string            `json:"status"`
	Snapshot     string            `json:"-"`
	Labels       map[string]string `json:"labels"` // blind label -> team
	Committee    json.RawMessage   `json:"committee,omitempty"`
	WinnerTeam   string            `json:"winner_team,omitempty"`
	LiveStatus   string            `json:"live_status,omitempty"`
	LiveNote     string            `json:"live_note,omitempty"`
	LiveDealID   string            `json:"live_deal_id,omitempty"`
	LiveSize     float64           `json:"live_size,omitempty"`
	LiveRisk     float64           `json:"live_risk,omitempty"`
	LiveEntry    float64           `json:"live_entry,omitempty"`
	LivePnL      *float64          `json:"live_pnl,omitempty"`
	LiveR        *float64          `json:"live_r,omitempty"`
	LiveClosedAt *time.Time        `json:"live_closed_at,omitempty"`
	LiveAttempt  string            `json:"-"` // a later try of the round's order (not stored)
	CostUSD      float64           `json:"cost_usd"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
	TraceID      string            `json:"trace_id,omitempty"` // Cloud Trace
}

// Proposal is one team's answer in a round; when it trades, it is also the
// team's paper position.
type Proposal struct {
	ID             string          `json:"id"`
	RoundID        string          `json:"round_id"`
	UserID         string          `json:"-"`
	Season         int             `json:"season"`
	Team           string          `json:"team"`
	Label          string          `json:"label,omitempty"`
	Epic           string          `json:"epic"`
	Action         string          `json:"action"`
	Entry          float64         `json:"entry,omitempty"`
	EntryMin       float64         `json:"entry_min,omitempty"`
	EntryMax       float64         `json:"entry_max,omitempty"`
	Stop           float64         `json:"stop,omitempty"`
	Target         float64         `json:"target,omitempty"`
	MaxHoldMin     int             `json:"max_hold_minutes,omitempty"`
	Confidence     float64         `json:"confidence"`
	Thesis         string          `json:"thesis"`
	Detail         json.RawMessage `json:"detail,omitempty"`
	JudgeScore     *float64        `json:"judge_score,omitempty"`
	CommitteeScore *float64        `json:"committee_score,omitempty"`
	Winner         bool            `json:"winner"`
	Valid          bool            `json:"valid"`
	CostUSD        float64         `json:"cost_usd"`
	LatencyMs      int64           `json:"latency_ms"`
	PaperStatus    string          `json:"paper_status"`
	HoldUntil      *time.Time      `json:"hold_until,omitempty"`
	CheckedUntil   *time.Time      `json:"-"`
	Exit           *float64        `json:"exit,omitempty"`
	ExitReason     string          `json:"exit_reason,omitempty"`
	R              *float64        `json:"r,omitempty"`
	ClosedAt       *time.Time      `json:"closed_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	InitStop       float64         `json:"initial_stop,omitempty"` // R is measured against it
	Milestone      int             `json:"milestone"`              // highest progress level reviewed (1=50%, 2=70%, 3=90%)
	Reviews        int             `json:"manager_reviews"`
	LastReviewAt   *time.Time      `json:"last_review_at,omitempty"`
	// Kind: team (a team's final idea), discovery (its discovery agent's
	// original idea when confirmation rejected or changed it), rule and random
	// (baselines), unmanaged (a team trade's twin the manager never touches).
	Kind      string    `json:"kind"`
	UpdatedAt time.Time `json:"updated_at"`
	// Position management.
	InitTarget   float64 `json:"initial_target,omitempty"`
	PeakProgress float64 `json:"peak_progress,omitempty"`
	Triggers     string  `json:"triggers,omitempty"` // comma-separated, already reviewed
}

// Proposal kinds.
const (
	KindTeam      = "team"
	KindDiscovery = "discovery"
	KindRule      = "rule"
	KindRandom    = "random"
	KindUnmanaged = "unmanaged"
	// KindForced is the setup a team gives when it says NONE: what it would
	// trade if it had to. Paper only, never judged or traded live; it
	// measures the team's trading skill on the rounds it sits out.
	KindForced = "forced"
	// KindEnterNow is a WAIT's counterfactual: the idea a confirmer said to
	// wait on, entered at once at the market with the idea's own stop and
	// target. Paper only, never judged or traded live; it measures whether
	// waiting helped (decided 2026-12-27).
	KindEnterNow = "enter_now"
	// KindExitVariant is a copy of the screener rule's paper trade with
	// different exits (a wider stop, a stop beyond the swing, a longer hold),
	// to learn whether more room or time would have helped. Paper only,
	// never managed or judged (decided 2026-12-30).
	KindExitVariant = "exit_variant"
	// The simple rule's study: its idea as an AI confirmer adjusted it, and
	// a copy an AI manager manages (the rule's own trade stays untouched).
	KindRuleConfirmed = "rule_confirmed"
	KindRuleManaged   = "rule_managed"
	// KindStrategy is a paper-only rule strategy's trade (the strategy league).
	KindStrategy = "strategy"
)

func jsonOr(b json.RawMessage, def string) string {
	if len(b) == 0 {
		return def
	}
	return string(b)
}

func timePtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

// SaveRound inserts or updates a round.
func (s *Store) SaveRound(ctx context.Context, r *Round) error {
	now := s.now().UTC()
	if r.ID == "" {
		r.ID, r.CreatedAt = NewID("rnd"), now
	}
	r.UpdatedAt = now
	labels, _ := json.Marshal(r.Labels)
	_, err := s.db.ExecContext(ctx, `INSERT INTO rounds (id, user_id, season, epic, trigger, status, snapshot, labels, committee,
		winner_team, live_status, live_note, live_deal_id, live_size, live_risk, live_entry, live_pnl, live_r, live_closed_at,
		cost_usd, created_at, updated_at, trace_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, labels = excluded.labels, committee = excluded.committee,
		winner_team = excluded.winner_team, live_status = excluded.live_status, live_note = excluded.live_note,
		live_deal_id = excluded.live_deal_id, live_size = excluded.live_size, live_risk = excluded.live_risk,
		live_entry = excluded.live_entry, live_pnl = excluded.live_pnl, live_r = excluded.live_r,
		live_closed_at = excluded.live_closed_at, cost_usd = excluded.cost_usd, updated_at = excluded.updated_at,
		trace_id = excluded.trace_id`,
		r.ID, r.UserID, r.Season, r.Epic, r.Trigger, r.Status, r.Snapshot, string(labels), jsonOr(r.Committee, "{}"),
		r.WinnerTeam, r.LiveStatus, r.LiveNote, r.LiveDealID, r.LiveSize, r.LiveRisk, r.LiveEntry, r.LivePnL, r.LiveR,
		unix(r.LiveClosedAt), r.CostUSD, r.CreatedAt.Unix(), now.Unix(), r.TraceID)
	return err
}

const roundCols = `id, user_id, season, epic, trigger, status, snapshot, labels, committee, winner_team, live_status, live_note,
	live_deal_id, live_size, live_risk, live_entry, live_pnl, live_r, live_closed_at, cost_usd, created_at, updated_at, trace_id`

func scanRound(rs interface{ Scan(...any) error }) (*Round, error) {
	var r Round
	var labels, committee string
	var pnl, rr sql.NullFloat64
	var closed sql.NullInt64
	var c, u int64
	if err := rs.Scan(&r.ID, &r.UserID, &r.Season, &r.Epic, &r.Trigger, &r.Status, &r.Snapshot, &labels, &committee,
		&r.WinnerTeam, &r.LiveStatus, &r.LiveNote, &r.LiveDealID, &r.LiveSize, &r.LiveRisk, &r.LiveEntry, &pnl, &rr, &closed,
		&r.CostUSD, &c, &u, &r.TraceID); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(labels), &r.Labels)
	r.Committee = json.RawMessage(committee)
	r.LivePnL, r.LiveR, r.LiveClosedAt = floatPtr(pnl), floatPtr(rr), timePtr(closed)
	r.CreatedAt, r.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
	return &r, nil
}

func (s *Store) Round(ctx context.Context, id string) (*Round, error) {
	r, err := scanRound(s.db.QueryRowContext(ctx, `SELECT `+roundCols+` FROM rounds WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return r, err
}

// Rounds lists a user's rounds since t, newest first. liveStatus filters when set.
func (s *Store) Rounds(ctx context.Context, userID string, since time.Time, liveStatus string, limit int) ([]*Round, error) {
	q := `SELECT ` + roundCols + ` FROM rounds WHERE created_at >= ?`
	args := []any{since.Unix()}
	if userID != "" {
		q += ` AND user_id = ?`
		args = append(args, userID)
	}
	if liveStatus != "" {
		q += ` AND live_status = ?`
		args = append(args, liveStatus)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Round
	for rows.Next() {
		r, err := scanRound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveProposal inserts or updates a proposal.
// SetProposalDetail replaces only a proposal's detail (so it can't overwrite
// a paper result written at the same time).
func (s *Store) SetProposalDetail(ctx context.Context, id string, detail []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE proposals SET detail = ?, updated_at = ? WHERE id = ?`, string(detail),
		s.now().UTC().Unix(), id)
	return err
}

func (s *Store) SaveProposal(ctx context.Context, p *Proposal) error {
	now := s.now().UTC()
	if p.ID == "" {
		p.ID, p.CreatedAt = NewID("prp"), now
	}
	if p.Kind == "" {
		p.Kind = KindTeam
	}
	p.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `INSERT INTO proposals (id, round_id, user_id, season, team, label, epic, action, entry,
		entry_min, entry_max, stop, target, max_hold_min, confidence, thesis, detail, judge_score, committee_score, winner, valid,
		cost_usd, latency_ms, paper_status, hold_until, checked_until, exit, exit_reason, r, closed_at, created_at,
		init_stop, milestone, reviews, last_review_at, kind, updated_at, init_target, peak_progress, triggers)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET label = excluded.label, action = excluded.action, entry = excluded.entry,
		entry_min = excluded.entry_min, entry_max = excluded.entry_max, stop = excluded.stop, target = excluded.target,
		max_hold_min = excluded.max_hold_min, confidence = excluded.confidence, thesis = excluded.thesis, detail = excluded.detail,
		judge_score = excluded.judge_score, committee_score = excluded.committee_score, winner = excluded.winner,
		valid = excluded.valid, cost_usd = excluded.cost_usd, latency_ms = excluded.latency_ms,
		paper_status = excluded.paper_status, hold_until = excluded.hold_until, checked_until = excluded.checked_until,
		exit = excluded.exit, exit_reason = excluded.exit_reason, r = excluded.r, closed_at = excluded.closed_at,
		init_stop = excluded.init_stop, milestone = excluded.milestone, reviews = excluded.reviews,
		last_review_at = excluded.last_review_at, updated_at = excluded.updated_at, init_target = excluded.init_target,
		peak_progress = excluded.peak_progress, triggers = excluded.triggers`,
		p.ID, p.RoundID, p.UserID, p.Season, p.Team, p.Label, p.Epic, p.Action, p.Entry, p.EntryMin, p.EntryMax, p.Stop,
		p.Target, p.MaxHoldMin, p.Confidence, p.Thesis, jsonOr(p.Detail, "{}"), p.JudgeScore, p.CommitteeScore, p.Winner,
		p.Valid, p.CostUSD, p.LatencyMs, p.PaperStatus, unix(p.HoldUntil), unix(p.CheckedUntil), p.Exit, p.ExitReason, p.R,
		unix(p.ClosedAt), p.CreatedAt.Unix(), p.InitStop, p.Milestone, p.Reviews, unix(p.LastReviewAt), p.Kind, now.Unix(),
		p.InitTarget, p.PeakProgress, p.Triggers)
	return err
}

const proposalCols = `id, round_id, user_id, season, team, label, epic, action, entry, entry_min, entry_max, stop, target,
	max_hold_min, confidence, thesis, detail, judge_score, committee_score, winner, valid, cost_usd, latency_ms, paper_status,
	hold_until, checked_until, exit, exit_reason, r, closed_at, created_at, init_stop, milestone, reviews, last_review_at, kind,
	updated_at, init_target, peak_progress, triggers`

// ProposalFilter selects proposals; empty fields match everything.
type ProposalFilter struct {
	UserID, RoundID, PaperStatus string
	Kind                         string // empty: every kind
	Season                       int
	Since                        time.Time
	Limit                        int
}

func (s *Store) Proposals(ctx context.Context, f ProposalFilter) ([]*Proposal, error) {
	q := `SELECT ` + proposalCols + ` FROM proposals WHERE created_at >= ?`
	args := []any{f.Since.Unix()}
	for _, c := range []struct {
		col string
		v   any
		on  bool
	}{{"user_id", f.UserID, f.UserID != ""}, {"round_id", f.RoundID, f.RoundID != ""},
		{"paper_status", f.PaperStatus, f.PaperStatus != ""}, {"season", f.Season, f.Season > 0},
		{"kind", f.Kind, f.Kind != ""}} {
		if c.on {
			q += ` AND ` + c.col + ` = ?`
			args = append(args, c.v)
		}
	}
	if f.Limit <= 0 {
		f.Limit = 5000
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at, team LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Proposal
	for rows.Next() {
		var p Proposal
		var detail string
		var js, cs, exit, r sql.NullFloat64
		var hold, checked, closed, reviewed sql.NullInt64
		var created, updated int64
		if err := rows.Scan(&p.ID, &p.RoundID, &p.UserID, &p.Season, &p.Team, &p.Label, &p.Epic, &p.Action, &p.Entry, &p.EntryMin,
			&p.EntryMax, &p.Stop, &p.Target, &p.MaxHoldMin, &p.Confidence, &p.Thesis, &detail, &js, &cs, &p.Winner, &p.Valid,
			&p.CostUSD, &p.LatencyMs, &p.PaperStatus, &hold, &checked, &exit, &p.ExitReason, &r, &closed, &created,
			&p.InitStop, &p.Milestone, &p.Reviews, &reviewed, &p.Kind, &updated, &p.InitTarget, &p.PeakProgress,
			&p.Triggers); err != nil {
			return nil, err
		}
		p.Detail = json.RawMessage(detail)
		p.JudgeScore, p.CommitteeScore, p.Exit, p.R = floatPtr(js), floatPtr(cs), floatPtr(exit), floatPtr(r)
		p.HoldUntil, p.CheckedUntil, p.ClosedAt = timePtr(hold), timePtr(checked), timePtr(closed)
		p.CreatedAt, p.LastReviewAt, p.UpdatedAt = time.Unix(created, 0).UTC(), timePtr(reviewed), time.Unix(updated, 0).UTC()
		out = append(out, &p)
	}
	return out, rows.Err()
}

// RoleCost is one agent role's model spend since t, all providers (role budgets).
func (s *Store) RoleCost(ctx context.Context, role string, since time.Time) (float64, error) {
	var c sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `SELECT SUM(cost_usd) FROM agent_decisions WHERE role = ? AND created_at >= ?`,
		role, since.Unix()).Scan(&c)
	return c.Float64, err
}

// ProviderCost is one provider's model spend since t (for budgets).
func (s *Store) ProviderCost(ctx context.Context, provider string, since time.Time) (float64, error) {
	var c sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `SELECT SUM(cost_usd) FROM agent_decisions WHERE provider = ? AND created_at >= ?`,
		provider, since.Unix()).Scan(&c)
	return c.Float64, err
}

// RiskCheck is one Risk Engine verdict, kept for audit and evaluation.
type RiskCheck struct {
	ID, UserID, RoundID, ProposalID, Epic, Direction string
	Allowed                                          bool
	Verdict                                          any
	Overrides                                        []string
	LatencyUs                                        int64
	CreatedAt                                        time.Time
}

func (s *Store) SaveRiskCheck(ctx context.Context, c *RiskCheck) error {
	if c.ID == "" {
		c.ID = NewID("rsk")
	}
	c.CreatedAt = s.now().UTC()
	v, _ := json.Marshal(c.Verdict)
	o, _ := json.Marshal(c.Overrides)
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO risk_checks (id, user_id, round_id, proposal_id, epic, direction, allowed, verdict,
		overrides, latency_us, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, c.UserID, c.RoundID, c.ProposalID, c.Epic,
			c.Direction, c.Allowed, string(v), string(o), c.LatencyUs, c.CreatedAt.Unix()); err != nil {
			return err
		}
		if err := s.emit(ctx, t, EvRiskValidated, c.ID, c.UserID, map[string]any{"round_id": c.RoundID, "epic": c.Epic,
			"allowed": c.Allowed, "overrides": c.Overrides}); err != nil {
			return err
		}
		if v, ok := c.Verdict.(interface{ ExceptionList() []string }); ok && !c.Allowed && len(v.ExceptionList()) > 0 {
			return s.emit(ctx, t, EvRiskException, c.ID, c.UserID, map[string]any{"round_id": c.RoundID,
				"exceptions": v.ExceptionList()})
		}
		return nil
	})
	return err
}

// Review is one Performance Review Agent report.
type Review struct {
	ID          string          `json:"id"`
	UserID      string          `json:"-"`
	Season      int             `json:"season"`
	PeriodStart time.Time       `json:"period_start"`
	PeriodEnd   time.Time       `json:"period_end"`
	Provider    string          `json:"provider"`
	Model       string          `json:"model"`
	Output      json.RawMessage `json:"output"`
	CostUSD     float64         `json:"cost_usd"`
	CreatedAt   time.Time       `json:"created_at"`
}

func (s *Store) SaveReview(ctx context.Context, r *Review) error {
	r.ID, r.CreatedAt = NewID("rev"), s.now().UTC()
	_, err := s.db.ExecContext(ctx, `INSERT INTO reviews (id, user_id, season, period_start, period_end, provider, model, output,
		cost_usd, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.UserID, r.Season, r.PeriodStart.Unix(),
		r.PeriodEnd.Unix(), r.Provider, r.Model, string(r.Output), r.CostUSD, r.CreatedAt.Unix())
	return err
}

// LatestReview is the newest review, or ErrNotFound.
func (s *Store) LatestReview(ctx context.Context, userID string) (*Review, error) {
	var r Review
	var out string
	var ps, pe, c int64
	err := s.db.QueryRowContext(ctx, `SELECT id, season, period_start, period_end, provider, model, output, cost_usd, created_at
		FROM reviews WHERE user_id = ? ORDER BY created_at DESC LIMIT 1`, userID).Scan(&r.ID, &r.Season, &ps, &pe, &r.Provider,
		&r.Model, &out, &r.CostUSD, &c)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.UserID, r.Output = userID, json.RawMessage(out)
	r.PeriodStart, r.PeriodEnd, r.CreatedAt = time.Unix(ps, 0).UTC(), time.Unix(pe, 0).UTC(), time.Unix(c, 0).UTC()
	return &r, nil
}

// Evaluation is one evaluator's rubric scores for one decision.
type Evaluation struct {
	ID, UserID, RoundID, ProposalID, Team, Role, Model, Evaluator, Explanation string
	Scores                                                                     map[string]float64
	CostUSD                                                                    float64
	CreatedAt                                                                  time.Time
}

func (s *Store) SaveEvaluation(ctx context.Context, e *Evaluation) error {
	e.ID, e.CreatedAt = NewID("evl"), s.now().UTC()
	sc, _ := json.Marshal(e.Scores)
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO evaluations (id, user_id, round_id, proposal_id, team, role, model, evaluator,
		scores, explanation, cost_usd, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, e.ID, e.UserID, e.RoundID,
			e.ProposalID, e.Team, e.Role, e.Model, e.Evaluator, string(sc), e.Explanation, e.CostUSD, e.CreatedAt.Unix()); err != nil {
			return err
		}
		return s.emit(ctx, t, EvModelEvaluation, e.ID, e.UserID, map[string]any{"round_id": e.RoundID, "team": e.Team,
			"evaluator": e.Evaluator, "scores": e.Scores})
	})
	return err
}

// EvaluationAverages are mean rubric scores per team and metric since t.
func (s *Store) EvaluationAverages(ctx context.Context, userID string, since time.Time) (map[string]map[string]float64, map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT team, proposal_id, scores FROM evaluations WHERE user_id = ? AND created_at >= ?`, userID, since.Unix())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	sum := map[string]map[string]float64{}
	per := map[string]map[string]int{} // a metric's own count: evaluators grade different metrics
	n := map[string]int{}              // decisions evaluated, whatever the number of evaluators
	seen := map[string]bool{}
	for rows.Next() {
		var team, proposal, raw string
		if err := rows.Scan(&team, &proposal, &raw); err != nil {
			return nil, nil, err
		}
		var sc map[string]float64
		if json.Unmarshal([]byte(raw), &sc) != nil {
			continue
		}
		if sum[team] == nil {
			sum[team], per[team] = map[string]float64{}, map[string]int{}
		}
		for k, v := range sc {
			sum[team][k] += v
			per[team][k]++
		}
		if !seen[proposal] {
			seen[proposal] = true
			n[team]++
		}
	}
	for team, m := range sum {
		for k := range m {
			m[k] = float64(int(m[k]/float64(per[team][k])*100+0.5)) / 100
		}
	}
	return sum, n, rows.Err()
}

// SecurityEvent is one Model Armor verdict on a model call.
type SecurityEvent struct {
	ID, TraceID, Agent, Provider, Model, Direction, Verdict, Template, Mode, Error string
	Filters                                                                        []string
	Blocked                                                                        bool
	LatencyMs                                                                      int64
	Chars                                                                          int
	EstCostUSD                                                                     float64
	CreatedAt                                                                      time.Time
}

func (s *Store) SaveSecurityEvent(ctx context.Context, e *SecurityEvent) error {
	e.ID, e.CreatedAt = NewID("sec"), s.now().UTC()
	f, _ := json.Marshal(e.Filters)
	if e.Filters == nil {
		f = []byte("[]")
	}
	err := s.inTx(ctx, func(t *tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO security_events (id, trace_id, agent, provider, model, direction, verdict, filters,
		template, mode, blocked, latency_ms, chars, est_cost_usd, error, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.ID, e.TraceID, e.Agent, e.Provider, e.Model, e.Direction, e.Verdict, string(f), e.Template, e.Mode, e.Blocked, e.LatencyMs,
			e.Chars, e.EstCostUSD, e.Error, e.CreatedAt.Unix()); err != nil {
			return err
		}
		if e.Verdict != "MATCH" {
			return nil
		}
		return s.emit(ctx, t, EvSecurityViolation, e.ID, "", map[string]any{"trace_id": e.TraceID, "agent": e.Agent,
			"provider": e.Provider, "model": e.Model, "direction": e.Direction, "filters": e.Filters, "blocked": e.Blocked})
	})
	return err
}

// SecurityEvents lists verdicts since t, newest first; onlyFlagged skips PASS.
func (s *Store) SecurityEvents(ctx context.Context, since time.Time, onlyFlagged bool, limit int) ([]SecurityEvent, error) {
	q := `SELECT id, trace_id, agent, provider, model, direction, verdict, filters, template, mode, blocked, latency_ms, chars,
		est_cost_usd, error, created_at FROM security_events WHERE created_at >= ?`
	if onlyFlagged {
		q += ` AND verdict != 'PASS'`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC LIMIT ?`, since.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecurityEvent
	for rows.Next() {
		var e SecurityEvent
		var f string
		var c int64
		if err := rows.Scan(&e.ID, &e.TraceID, &e.Agent, &e.Provider, &e.Model, &e.Direction, &e.Verdict, &f, &e.Template, &e.Mode,
			&e.Blocked, &e.LatencyMs, &e.Chars, &e.EstCostUSD, &e.Error, &c); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(f), &e.Filters)
		e.CreatedAt = time.Unix(c, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// SecurityStats counts verdicts since t.
func (s *Store) SecurityStats(ctx context.Context, since time.Time) (map[string]int, float64, int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT verdict, COUNT(*), SUM(est_cost_usd), MAX(latency_ms) FROM security_events
		WHERE created_at >= ? GROUP BY verdict`, since.Unix())
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	out := map[string]int{}
	var cost float64
	var maxLat int64
	for rows.Next() {
		var v string
		var n int
		var c float64
		var l int64
		if err := rows.Scan(&v, &n, &c, &l); err != nil {
			return nil, 0, 0, err
		}
		out[v], cost = n, cost+c
		if l > maxLat {
			maxLat = l
		}
	}
	return out, cost, maxLat, rows.Err()
}

// RiskChecks lists Risk Engine verdicts since t, newest first.
func (s *Store) RiskChecks(ctx context.Context, userID string, since time.Time, onlyRefused bool, limit int) ([]map[string]any, error) {
	q := `SELECT id, round_id, proposal_id, epic, direction, allowed, verdict, overrides, latency_us, created_at FROM risk_checks
		WHERE user_id = ? AND created_at >= ?`
	if onlyRefused {
		q += ` AND allowed = 0`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC LIMIT ?`, userID, since.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, round, prop, epic, dir, verdict, over string
		var allowed bool
		var lat, c int64
		if err := rows.Scan(&id, &round, &prop, &epic, &dir, &allowed, &verdict, &over, &lat, &c); err != nil {
			return nil, err
		}
		var v, o any
		_ = json.Unmarshal([]byte(verdict), &v)
		_ = json.Unmarshal([]byte(over), &o)
		out = append(out, map[string]any{"id": id, "round_id": round, "proposal_id": prop, "epic": epic, "direction": dir,
			"allowed": allowed, "verdict": v, "overrides": o, "latency_us": lat, "at": time.Unix(c, 0).UTC()})
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Domain events (spec §17). They are written to the outbox in the same
// transaction as the state change they describe, then published to Pub/Sub;
// consumers record what they handled so a redelivery does nothing.

// Event types.
const (
	EvScanCompleted          = "market.scan.completed"
	EvCandidateCreated       = "candidate.created"
	EvCandidateUpdated       = "candidate.updated"
	EvCandidateEntry         = "candidate.entry.triggered"
	EvCandidateReview        = "candidate.review.requested"
	EvCandidateConfirmed     = "candidate.confirmed"
	EvCandidateInvalidated   = "candidate.invalidated"
	EvCandidateExpired       = "candidate.expired"
	EvRiskValidated          = "risk.validation.completed"
	EvRiskException          = "risk.exception.requested"
	EvExecutionStarted       = "trade.execution.started"
	EvExecutionCompleted     = "trade.execution.completed"
	EvExecutionFailed        = "trade.execution.failed"
	EvExecutionReconcile     = "trade.execution.reconciliation_required"
	EvPositionOpened         = "position.opened"
	EvPositionMilestone      = "position.milestone.reached"
	EvPositionReview         = "position.review.requested"
	EvPositionProtection     = "position.protection.updated"
	EvPositionCloseRequested = "position.close.requested"
	EvPositionClosed         = "position.closed"
	EvModelInvocation        = "model.invocation.completed"
	EvModelEvaluation        = "model.evaluation.completed"
	EvSecurityViolation      = "security.violation.detected"
	EvBudgetThreshold        = "budget.threshold.reached"
)

// OutboxEvent is one event waiting to be (or already) published.
type OutboxEvent struct {
	ID          string          `json:"event_id"`
	Type        string          `json:"type"`
	AggregateID string          `json:"aggregate_id,omitempty"`
	UserID      string          `json:"user_id,omitempty"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
}

type execer interface {
	ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error)
}

func (s *Store) emit(ctx context.Context, ex execer, typ, aggregate, userID string, payload any) error {
	b, _ := json.Marshal(payload)
	ev := OutboxEvent{ID: NewID("evt"), Type: typ, AggregateID: aggregate, UserID: userID, Payload: b, CreatedAt: s.now().UTC()}
	_, err := ex.ExecContext(ctx, `INSERT INTO outbox (id, type, aggregate_id, user_id, payload, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, ev.ID, typ, aggregate, userID, string(b), ev.CreatedAt.Unix())
	if err != nil {
		return err
	}
	if t, ok := ex.(*tx); ok {
		t.events = append(t.events, ev)
	} else {
		s.announce(ev)
	}
	return nil
}

func (s *Store) announce(evs ...OutboxEvent) {
	if s.OnEvent == nil {
		return
	}
	for _, e := range evs {
		s.OnEvent(e)
	}
}

// Emit records an event on its own (for changes not written by the store).
func (s *Store) Emit(ctx context.Context, typ, aggregate, userID string, payload any) error {
	return s.emit(ctx, s.db, typ, aggregate, userID, payload)
}

// inTx runs fn in a transaction (the state change and its events together).
func (s *Store) inTx(ctx context.Context, fn func(t *tx) error) error {
	t, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(t); err != nil {
		t.Rollback()
		return err
	}
	if err := t.Commit(); err != nil {
		return err
	}
	s.announce(t.events...)
	return nil
}

// PendingEvents are unpublished events, oldest first.
func (s *Store) PendingEvents(ctx context.Context, limit int) ([]OutboxEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, type, aggregate_id, user_id, payload, created_at FROM outbox
		WHERE published_at IS NULL ORDER BY created_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEvent
	for rows.Next() {
		var e OutboxEvent
		var p string
		var c int64
		if err := rows.Scan(&e.ID, &e.Type, &e.AggregateID, &e.UserID, &p, &c); err != nil {
			return nil, err
		}
		e.Payload, e.CreatedAt = json.RawMessage(p), time.Unix(c, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkPublished records the outcome of a publish attempt.
func (s *Store) MarkPublished(ctx context.Context, ids []string, errMsg string) error {
	for _, id := range ids {
		var err error
		if errMsg == "" {
			_, err = s.db.ExecContext(ctx, `UPDATE outbox SET published_at = ?, attempts = attempts + 1 WHERE id = ?`, s.now().Unix(), id)
		} else {
			_, err = s.db.ExecContext(ctx, `UPDATE outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`, errMsg, id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// FirstDelivery records that consumer handled event id; false when it was
// already handled (a redelivery).
func (s *Store) FirstDelivery(ctx context.Context, consumer, id string) (bool, error) {
	_, err := s.db.ExecContext(ctx, `INSERT INTO processed_events (event_id, consumer, processed_at) VALUES (?, ?, ?)`,
		consumer+":"+id, consumer, s.now().Unix())
	if err != nil {
		if isUnique(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// OutboxStats counts pending and published events.
func (s *Store) OutboxStats(ctx context.Context) (pending, published int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN published_at IS NULL THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN published_at IS NULL THEN 0 ELSE 1 END), 0) FROM outbox`).Scan(&pending, &published)
	return
}

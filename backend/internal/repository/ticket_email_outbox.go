package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
)

const (
	ticketEmailOutboxLeaseSeconds       = 60
	ticketEmailOutboxMaxAttempts        = 10
	ticketEmailOutboxBaseBackoffSeconds = 30
	ticketEmailOutboxMaxBackoffSeconds  = 3600
	ticketEmailOutboxMaxErrorRunes      = 500
)

type ticketEmailJob struct {
	ID        int64
	TicketID  int64
	MessageID int64
	Attempts  int
}

// queueTicketReplyEmail enqueues a notification job in the same transaction
// that inserted the reply message. One message maps to at most one job.
func queueTicketReplyEmail(ctx context.Context, tx *sql.Tx, ticketID, messageID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ticket_email_outbox (ticket_id, message_id)
		VALUES ($1, $2)
		ON CONFLICT (message_id) DO NOTHING`, ticketID, messageID)
	return err
}

// ticketEmailBackoffSeconds computes the retry delay after the given attempt
// count. It matches the upstream schedule (60s, 120s, ... capped at 1h) and
// keeps a failed job parked at the cap instead of retrying in a tight loop.
func ticketEmailBackoffSeconds(attempts int) int {
	if attempts < 1 {
		attempts = 1
	}
	exponent := min(attempts, 7)
	delay := ticketEmailOutboxBaseBackoffSeconds * (1 << exponent)
	if delay > ticketEmailOutboxMaxBackoffSeconds {
		return ticketEmailOutboxMaxBackoffSeconds
	}
	return delay
}

func ticketEmailErrorSummary(err error) string {
	if err == nil {
		return ""
	}
	summary := fmt.Sprintf("%T: %v", err, err)
	runes := []rune(summary)
	if len(runes) > ticketEmailOutboxMaxErrorRunes {
		summary = string(runes[:ticketEmailOutboxMaxErrorRunes])
	}
	return strings.TrimSpace(summary)
}

// ProcessPendingEmail claims one due outbox job with a 60s lease, delivers it
// outside the transaction, then deletes it on success/not-found or records the
// failure and exponential backoff. It returns processed=true when a job was
// claimed and finished (regardless of delivery success).
func (r *ticketRepository) ProcessPendingEmail(ctx context.Context, deliver func(context.Context, int64, int64) error) (bool, error) {
	if deliver == nil {
		return false, fmt.Errorf("missing ticket email sender")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var job ticketEmailJob
	err = tx.QueryRowContext(ctx, `SELECT id, ticket_id, message_id, attempts FROM ticket_email_outbox
		WHERE next_attempt_at <= clock_timestamp()
			AND (locked_until IS NULL OR locked_until <= clock_timestamp())
		ORDER BY next_attempt_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`).
		Scan(&job.ID, &job.TicketID, &job.MessageID, &job.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if job.ID <= 0 || job.TicketID <= 0 || job.MessageID <= 0 {
		return false, fmt.Errorf("invalid ticket email job")
	}
	_, err = tx.ExecContext(ctx, `UPDATE ticket_email_outbox
		SET locked_until = clock_timestamp() + ($2 * INTERVAL '1 second'), updated_at = clock_timestamp()
		WHERE id = $1`, job.ID, ticketEmailOutboxLeaseSeconds)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	deliveryErr := deliver(ctx, job.TicketID, job.MessageID)
	finish, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = finish.Rollback() }()
	if deliveryErr == nil || errors.Is(deliveryErr, ticket.ErrTicketNotFound) {
		_, err = finish.ExecContext(ctx, `DELETE FROM ticket_email_outbox WHERE id = $1`, job.ID)
	} else {
		attempts := job.Attempts
		if attempts < 0 {
			attempts = 0
		}
		attempts = min(attempts+1, ticketEmailOutboxMaxAttempts)
		delay := ticketEmailBackoffSeconds(attempts)
		_, err = finish.ExecContext(ctx, `UPDATE ticket_email_outbox
			SET attempts = $2, next_attempt_at = clock_timestamp() + ($3 * INTERVAL '1 second'),
				locked_until = NULL, last_error = $4, updated_at = clock_timestamp()
			WHERE id = $1`, job.ID, attempts, delay, ticketEmailErrorSummary(deliveryErr))
	}
	if err != nil {
		return false, err
	}
	if err := finish.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

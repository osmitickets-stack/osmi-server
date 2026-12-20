package email

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RefundNoticeJob contains the message prepared by the audit trigger. Its body
// is never logged; only the opaque job ID may appear in operational errors.
type RefundNoticeJob struct {
	ID                         int64
	Recipient, Subject, Body   string
	AttemptID                  uuid.UUID
	AttemptNumber, MaxAttempts int
}

type RefundNoticeOutbox struct{ pool *pgxpool.Pool }

func NewRefundNoticeOutbox(pool *pgxpool.Pool) *RefundNoticeOutbox {
	return &RefundNoticeOutbox{pool: pool}
}

func (o *RefundNoticeOutbox) ClaimNext(ctx context.Context) (*RefundNoticeJob, error) {
	if o == nil || o.pool == nil {
		return nil, errors.New("refund notice outbox unavailable")
	}
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	job := &RefundNoticeJob{}
	err = tx.QueryRow(ctx, `SELECT id,recipient_email::text,subject,body,attempts,max_attempts
		FROM notifications.messages
		WHERE refund_audit_id IS NOT NULL AND status IN ('pending','retrying')
		AND attempts < max_attempts AND next_retry_at <= now()
		ORDER BY next_retry_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(
		&job.ID, &job.Recipient, &job.Subject, &job.Body, &job.AttemptNumber, &job.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job.AttemptNumber++
	job.AttemptID = uuid.New()
	_, err = tx.Exec(ctx, `UPDATE notifications.messages SET status='preparing',attempts=$2,
		current_attempt_id=$3,lease_until=now()+interval '2 minutes',next_retry_at=NULL
		WHERE id=$1 AND status IN ('pending','retrying')`, job.ID, job.AttemptNumber, job.AttemptID)
	if err != nil {
		return nil, err
	}
	return job, tx.Commit(ctx)
}

func (o *RefundNoticeOutbox) BeginSend(ctx context.Context, job *RefundNoticeJob) error {
	if o == nil || o.pool == nil || job == nil {
		return errors.New("refund notice missing")
	}
	tag, err := o.pool.Exec(ctx, `UPDATE notifications.messages SET status='sending'
		WHERE id=$1 AND current_attempt_id=$2 AND status='preparing' AND lease_until>now()`, job.ID, job.AttemptID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("refund notice preparation lease expired")
	}
	return nil
}

func (o *RefundNoticeOutbox) MarkAccepted(ctx context.Context, job *RefundNoticeJob, messageID string) error {
	if o == nil || o.pool == nil || job == nil || messageID == "" {
		return errors.New("refund notice acceptance invalid")
	}
	tag, err := o.pool.Exec(ctx, `UPDATE notifications.messages
		SET status='accepted',provider_message_id=$3,lease_until=NULL,sent_at=now(),last_error=NULL
		WHERE id=$1 AND current_attempt_id=$2 AND status IN ('sending','acceptance_unknown')
		AND (provider_message_id IS NULL OR provider_message_id=$3)`, job.ID, job.AttemptID, messageID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("refund notice acceptance did not match attempt")
	}
	return nil
}

func (o *RefundNoticeOutbox) MarkFailure(ctx context.Context, job *RefundNoticeJob, kind SendFailureKind, code string) error {
	if o == nil || o.pool == nil || job == nil {
		return errors.New("refund notice missing")
	}
	if code == "" || len(code) > 64 {
		code = "transport_error"
	}
	status := "acceptance_unknown"
	var next *time.Time
	switch kind {
	case SendRetrySafe:
		status = "retrying"
		if job.AttemptNumber >= job.MaxAttempts {
			status = "exhausted"
		} else {
			at := time.Now().UTC().Add(time.Minute * time.Duration(1<<(job.AttemptNumber-1)))
			next = &at
		}
	case SendDefinitive:
		status = "rejected"
	}
	tag, err := o.pool.Exec(ctx, `UPDATE notifications.messages SET status=$3,last_error=$4,
		next_retry_at=$5,lease_until=NULL WHERE id=$1 AND current_attempt_id=$2
		AND status IN ('preparing','sending')`, job.ID, job.AttemptID, status, code, next)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("refund notice failure did not match attempt")
	}
	return nil
}

// A crash before BeginSend is safe to retry. A crash after it may have reached
// SES, so the job is held and never automatically sent with a new attempt.
func (o *RefundNoticeOutbox) HoldExpiredLeases(ctx context.Context) error {
	if o == nil || o.pool == nil {
		return errors.New("refund notice outbox unavailable")
	}
	_, err := o.pool.Exec(ctx, `UPDATE notifications.messages
		SET status=CASE WHEN attempts>=max_attempts THEN 'exhausted' ELSE 'retrying' END,
		next_retry_at=CASE WHEN attempts>=max_attempts THEN NULL
		ELSE now()+make_interval(mins => (1 << (attempts-1))) END,
		lease_until=NULL,last_error='pre_send_lease_expired'
		WHERE refund_audit_id IS NOT NULL AND status='preparing' AND lease_until<now()`)
	if err != nil {
		return err
	}
	_, err = o.pool.Exec(ctx, `UPDATE notifications.messages
		SET status='acceptance_unknown',next_retry_at=NULL,lease_until=NULL,
		last_error='send_lease_expired'
		WHERE refund_audit_id IS NOT NULL AND status='sending' AND lease_until<now()`)
	return err
}

type RefundNoticeSender interface {
	SendRefundNotice(recipient, subject, body string, attemptID uuid.UUID) (string, error)
}

type RefundNoticeDispatcher struct {
	outbox *RefundNoticeOutbox
	sender RefundNoticeSender
}

func NewRefundNoticeDispatcher(pool *pgxpool.Pool, sender RefundNoticeSender) *RefundNoticeDispatcher {
	return &RefundNoticeDispatcher{outbox: NewRefundNoticeOutbox(pool), sender: sender}
}

func (d *RefundNoticeDispatcher) ProcessOne(ctx context.Context) (bool, error) {
	if d == nil || d.outbox == nil || d.sender == nil {
		return false, errors.New("refund notice dispatcher unavailable")
	}
	job, err := d.outbox.ClaimNext(ctx)
	if err != nil || job == nil {
		return false, err
	}
	// Recipient suppression is checked before the uncertain send window.
	suppressed, err := NewTicketEmailOutbox(d.outbox.pool).IsSuppressed(ctx, job.Recipient)
	if err != nil {
		return true, d.outbox.MarkFailure(ctx, job, SendRetrySafe, "suppression_read_failed")
	}
	if suppressed {
		return true, d.outbox.MarkFailure(ctx, job, SendDefinitive, "recipient_suppressed")
	}
	if err := d.outbox.BeginSend(ctx, job); err != nil {
		return true, err
	}
	messageID, err := d.sender.SendRefundNotice(job.Recipient, job.Subject, job.Body, job.AttemptID)
	if err != nil {
		failure := classifySendFailure(err)
		if markErr := d.outbox.MarkFailure(ctx, job, failure.Kind, failure.Code); markErr != nil {
			return true, fmt.Errorf("refund notice %d result recording failed: %w", job.ID, markErr)
		}
		return true, fmt.Errorf("refund notice %d requires attention: %s", job.ID, failure.Code)
	}
	if messageID == "" {
		if markErr := d.outbox.MarkFailure(ctx, job, SendAcceptanceUnknown, "ses_outcome_unknown"); markErr != nil {
			return true, markErr
		}
		return true, fmt.Errorf("refund notice %d held for SES reconciliation", job.ID)
	}
	if err := d.outbox.MarkAccepted(ctx, job, messageID); err != nil {
		return true, fmt.Errorf("refund notice %d acceptance recording failed: %w", job.ID, err)
	}
	return true, nil
}

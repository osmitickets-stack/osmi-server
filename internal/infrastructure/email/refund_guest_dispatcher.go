package email

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type RefundGuestChallengeSender interface {
	SendRefundGuestChallenge(recipient, code string, attemptID uuid.UUID) (string, error)
}

type RefundGuestDispatcher struct {
	pool   *pgxpool.Pool
	sender RefundGuestChallengeSender
}

func NewRefundGuestDispatcher(pool *pgxpool.Pool, sender RefundGuestChallengeSender) *RefundGuestDispatcher {
	return &RefundGuestDispatcher{pool: pool, sender: sender}
}

func (d *RefundGuestDispatcher) HoldExpiredLeases(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, `WITH held AS (
		UPDATE billing.refund_guest_send_attempts s SET status='acceptance_unknown'
		FROM billing.refund_guest_access a WHERE s.id=a.challenge_attempt_id
		AND s.status='sending' AND a.challenge_delivery_status='sending'
		AND a.challenge_send_lease_until<=now() RETURNING s.id
	) UPDATE billing.refund_guest_access a SET challenge_delivery_status='acceptance_unknown',
		challenge_send_lease_until=NULL FROM held WHERE a.challenge_attempt_id=held.id
		AND a.challenge_delivery_status='sending'`)
	return err
}

func (d *RefundGuestDispatcher) ProcessOne(ctx context.Context) (bool, error) {
	code, digest, err := newEmailChallenge()
	if err != nil {
		return false, err
	}
	attempt := uuid.New()
	recipient, processed, err := d.reserveSend(ctx, digest, attempt)
	if err != nil || recipient == "" {
		return processed, err
	}
	messageID, sendErr := d.sender.SendRefundGuestChallenge(recipient, code, attempt)
	status := "accepted"
	if sendErr != nil || messageID == "" {
		status = "acceptance_unknown"
		messageID = ""
	}
	// A lost result leaves a sending lease for reconciliation, never resending.
	return true, d.recordResult(ctx, attempt, status, messageID)
}

// Selection, hash persistence and reservation commit together. Before the
// commit another worker can safely try. After it nobody can resend this attempt.
func (d *RefundGuestDispatcher) reserveSend(ctx context.Context, digest [32]byte, attempt uuid.UUID) (string, bool, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	var requestID int64
	var recipient string
	var expectedDigest string
	var registered bool
	err = tx.QueryRow(ctx, `SELECT a.request_id, COALESCE(o.customer_email::text,''),
		COALESCE(a.challenge_recipient_sha256,''), o.customer_id IS NOT NULL
		FROM billing.refund_guest_access a JOIN billing.refund_requests r ON r.id=a.request_id
		JOIN billing.orders o ON o.id=r.order_id
		WHERE a.challenge_delivery_status='pending' AND a.challenge_attempt_id IS NULL
		AND a.challenge_expires_at>now()+interval '20 seconds' ORDER BY a.updated_at,a.request_id
		LIMIT 1 FOR UPDATE OF a SKIP LOCKED`).Scan(&requestID, &recipient, &expectedDigest, &registered)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	hash := recipientHash(recipient)
	if registered || recipient == "" || hash != expectedDigest {
		return "", true, rejectGuestEmail(ctx, tx, requestID)
	}
	var suppressed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notifications.email_suppressions
		WHERE recipient_sha256=$1)`, hash).Scan(&suppressed); err != nil {
		return "", true, err
	}
	if suppressed {
		return "", true, rejectGuestEmail(ctx, tx, requestID)
	}
	_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_hash=$2,
		challenge_attempt_id=$3, challenge_delivery_status='sending',
		challenge_send_lease_until=now()+interval '2 minutes'
		WHERE request_id=$1`, requestID, digest[:], attempt)
	if err != nil {
		return "", true, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.refund_guest_send_attempts
		(id,request_id,recipient_sha256,status) VALUES ($1,$2,$3,'sending')`, attempt, requestID, hash)
	if err != nil {
		return "", true, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", true, err
	}
	return recipient, true, nil
}

func rejectGuestEmail(ctx context.Context, tx pgx.Tx, requestID int64) error {
	_, err := tx.Exec(ctx, `UPDATE billing.refund_guest_access
		SET challenge_delivery_status='rejected' WHERE request_id=$1`, requestID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (d *RefundGuestDispatcher) recordResult(ctx context.Context, attempt uuid.UUID, status, messageID string) error {
	_, err := d.pool.Exec(ctx, `WITH recorded AS (
		UPDATE billing.refund_guest_send_attempts
		SET status=CASE WHEN status='sending' THEN $2 ELSE status END,
		message_id=COALESCE(message_id,NULLIF($3,'')) WHERE id=$1 RETURNING id,status,message_id
	) UPDATE billing.refund_guest_access a SET challenge_delivery_status=recorded.status,
		challenge_message_id=recorded.message_id,challenge_send_lease_until=NULL
		FROM recorded WHERE a.challenge_attempt_id=recorded.id`, attempt, status, messageID)
	return err
}

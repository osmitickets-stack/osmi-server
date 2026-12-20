package email

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// recordRefundNoticeEvent accepts SES feedback only for a persisted refund
// notice attempt and matching recipient. It never treats a Send event as a
// confirmed delivery and never degrades a delivered/complained result.
func (o *TicketEmailOutbox) recordRefundNoticeEvent(ctx context.Context, event *SESEvent) error {
	if o == nil || o.pool == nil {
		return ErrUntrackedSESEvent
	}
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id int64
	var status, recipient string
	var messageID *string
	err = tx.QueryRow(ctx, `SELECT id,status,recipient_email::text,provider_message_id
		FROM notifications.messages WHERE refund_audit_id IS NOT NULL
		AND current_attempt_id=$1 FOR UPDATE`, event.AttemptID).Scan(&id, &status, &recipient, &messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return o.recordRefundGuestEvent(ctx, event)
	}
	if err != nil {
		return err
	}
	if messageID != nil && *messageID != "" && *messageID != event.Mail.MessageID {
		return errors.New("refund notice SES message mismatch")
	}
	if len(event.Mail.Destination) > 0 {
		matched := false
		for _, address := range event.Mail.Destination {
			matched = matched || strings.EqualFold(strings.TrimSpace(address), recipient)
		}
		if !matched {
			return errors.New("refund notice recipient mismatch")
		}
	}
	if event.EventType == "Bounce" || event.EventType == "Complaint" {
		matched := false
		for _, address := range affectedRecipients(event) {
			matched = matched || strings.EqualFold(strings.TrimSpace(address), recipient)
		}
		if event.EventType == "Complaint" && len(affectedRecipients(event)) == 0 && len(event.Mail.Destination) == 1 {
			matched = strings.EqualFold(strings.TrimSpace(event.Mail.Destination[0]), recipient)
		}
		if !matched {
			return errors.New("refund notice feedback recipient mismatch")
		}
	}
	newStatus := eventStatus(event.EventType)
	if shouldAdvanceJob(status, newStatus, true) {
		_, err = tx.Exec(ctx, `UPDATE notifications.messages SET status=$2::text,
			provider_message_id=COALESCE(provider_message_id,$3),last_event_at=now(),
			lease_until=NULL,next_retry_at=NULL,
			delivered_at=CASE WHEN $2::text='delivered' THEN COALESCE(delivered_at,now()) ELSE delivered_at END
			WHERE id=$1`, id, newStatus, event.Mail.MessageID)
	} else if messageID == nil || *messageID == "" {
		_, err = tx.Exec(ctx, `UPDATE notifications.messages SET provider_message_id=$2 WHERE id=$1`, id, event.Mail.MessageID)
	}
	if err != nil {
		return err
	}
	if (event.EventType == "Bounce" && event.Bounce.BounceType == "Permanent") || event.EventType == "Complaint" {
		if !strings.HasSuffix(strings.ToLower(recipient), "@simulator.amazonses.com") {
			reason := strings.ToLower(event.EventType)
			_, err = tx.Exec(ctx, `INSERT INTO notifications.email_suppressions(recipient_sha256,reason)
				VALUES($1,$2) ON CONFLICT (recipient_sha256) DO UPDATE
				SET reason=EXCLUDED.reason,updated_at=now()
				WHERE email_suppressions.reason='bounce' AND EXCLUDED.reason='complaint'`, recipientHash(recipient), reason)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func (o *TicketEmailOutbox) recordRefundGuestEvent(ctx context.Context, event *SESEvent) error {
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var requestID int64
	var status, recipient string
	var messageID *string
	err = tx.QueryRow(ctx, `SELECT a.request_id,a.challenge_delivery_status,o.customer_email::text,a.challenge_message_id
		FROM billing.refund_guest_access a JOIN billing.refund_requests r ON r.id=a.request_id
		JOIN billing.orders o ON o.id=r.order_id
		WHERE a.challenge_attempt_id=$1 FOR UPDATE OF a`, event.AttemptID).Scan(&requestID, &status, &recipient, &messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUntrackedSESEvent
	}
	if err != nil {
		return err
	}
	if messageID != nil && *messageID != "" && *messageID != event.Mail.MessageID {
		return errors.New("refund challenge SES message mismatch")
	}
	if len(event.Mail.Destination) > 0 {
		matched := false
		for _, address := range event.Mail.Destination {
			matched = matched || strings.EqualFold(strings.TrimSpace(address), recipient)
		}
		if !matched {
			return errors.New("refund challenge recipient mismatch")
		}
	}
	if event.EventType == "Bounce" || event.EventType == "Complaint" {
		matched := false
		for _, address := range affectedRecipients(event) {
			matched = matched || strings.EqualFold(strings.TrimSpace(address), recipient)
		}
		if event.EventType == "Complaint" && len(affectedRecipients(event)) == 0 && len(event.Mail.Destination) == 1 {
			matched = strings.EqualFold(strings.TrimSpace(event.Mail.Destination[0]), recipient)
		}
		if !matched {
			return errors.New("refund challenge feedback recipient mismatch")
		}
	}
	newStatus := eventStatus(event.EventType)
	if shouldAdvanceJob(status, newStatus, true) {
		_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_delivery_status=$2::text,
			challenge_message_id=COALESCE(challenge_message_id,$3)
			WHERE request_id=$1`, requestID, newStatus, event.Mail.MessageID)
	} else if messageID == nil || *messageID == "" {
		_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_message_id=$2
			WHERE request_id=$1`, requestID, event.Mail.MessageID)
	}
	if err != nil {
		return err
	}
	if (event.EventType == "Bounce" && event.Bounce.BounceType == "Permanent") || event.EventType == "Complaint" {
		if !strings.HasSuffix(strings.ToLower(recipient), "@simulator.amazonses.com") {
			reason := strings.ToLower(event.EventType)
			_, err = tx.Exec(ctx, `INSERT INTO notifications.email_suppressions(recipient_sha256,reason)
				VALUES($1,$2) ON CONFLICT (recipient_sha256) DO UPDATE
				SET reason=EXCLUDED.reason,updated_at=now()
				WHERE email_suppressions.reason='bounce' AND EXCLUDED.reason='complaint'`, recipientHash(recipient), reason)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

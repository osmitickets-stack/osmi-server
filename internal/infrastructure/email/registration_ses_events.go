package email

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Registration feedback is matched by opaque attempt ID and recipient hash.
// The audit survives consumption of the code; late Delivery/Complaint events
// therefore never become anonymous DLQ entries or alter ticket mail states.
func (o *TicketEmailOutbox) recordRegistrationSESEvent(ctx context.Context, event *SESEvent, newStatus string) error {
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var expectedHash, previousStatus string
	var previousMessageID *string
	err = tx.QueryRow(ctx, `SELECT recipient_sha256,status,provider_message_id
		FROM auth.customer_registration_send_attempts WHERE id=$1 FOR UPDATE`, event.AttemptID).
		Scan(&expectedHash, &previousStatus, &previousMessageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUntrackedSESEvent
	}
	if err != nil {
		return err
	}
	if previousMessageID != nil && *previousMessageID != event.Mail.MessageID {
		return errors.New("registration SES message ID mismatch")
	}
	matched := false
	for _, destination := range event.Mail.Destination {
		matched = matched || strings.EqualFold(recipientHash(destination), expectedHash)
	}
	if !matched {
		return errors.New("registration SES recipient mismatch")
	}
	if event.EventType == "Bounce" || event.EventType == "Complaint" {
		affected := affectedRecipients(event)
		matched = false
		for _, address := range affected {
			matched = matched || strings.EqualFold(recipientHash(address), expectedHash)
		}
		if event.EventType == "Complaint" && len(affected) == 0 && len(event.Mail.Destination) == 1 {
			matched = true
		}
		if !matched {
			return errors.New("registration SES feedback recipient mismatch")
		}
	}
	if eventRank(newStatus) > eventRank(previousStatus) || previousMessageID == nil {
		_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_send_attempts
			SET status=$2,provider_message_id=$3,last_event_at=now() WHERE id=$1`,
			event.AttemptID, newStatus, event.Mail.MessageID)
		if err != nil {
			return err
		}
	}
	if (event.EventType == "Bounce" && event.Bounce.BounceType == "Permanent") || event.EventType == "Complaint" {
		// The original delivery destination is checked above; only that mailbox
		// is suppressed. No user, order or ticket is changed.
		reason := strings.ToLower(event.EventType)
		_, err = tx.Exec(ctx, `INSERT INTO notifications.email_suppressions(recipient_sha256,reason)
			VALUES($1,$2) ON CONFLICT(recipient_sha256) DO UPDATE SET
			reason=EXCLUDED.reason,updated_at=now()
			WHERE email_suppressions.reason='bounce' AND EXCLUDED.reason='complaint'`, expectedHash, reason)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

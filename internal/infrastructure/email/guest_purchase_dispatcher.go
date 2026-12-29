package email

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type GuestPurchaseSender interface {
	SendGuestPurchaseChallenge(recipient, code string, attemptID uuid.UUID) (string, error)
}

type GuestPurchaseDispatcher struct {
	pool         *pgxpool.Pool
	sender       GuestPurchaseSender
	buyerSupport bool
}

func NewGuestPurchaseDispatcher(pool *pgxpool.Pool, sender GuestPurchaseSender) *GuestPurchaseDispatcher {
	return &GuestPurchaseDispatcher{pool: pool, sender: sender}
}

type buyerSupportChallengeSender interface {
	SendBuyerSupportChallenge(recipient, code string, attemptID uuid.UUID) (string, error)
}

func (d *GuestPurchaseDispatcher) EnableBuyerSupport() { d.buyerSupport = true }

// The attempt is committed before the network call. A worker crash or an
// unknown outcome can never turn the same attempt back into an outgoing job.
func (d *GuestPurchaseDispatcher) ProcessOne(ctx context.Context) (bool, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var key []byte
	var purpose string
	// to_jsonb lets a regular A5.4 Worker on migration 30 keep its old
	// behavior. On migration 31 the support purpose is never dispatched
	// while the flag is off.
	err = tx.QueryRow(ctx, `SELECT mailbox_key,COALESCE(to_jsonb(c)->>'purpose','guest_purchase')
	  FROM billing.guest_purchase_challenges c
	  WHERE delivery_status='pending' AND expires_at>now()+interval '20 seconds'
	    AND ($1 OR COALESCE(to_jsonb(c)->>'purpose','guest_purchase')='guest_purchase')
	  ORDER BY created_at,mailbox_key LIMIT 1 FOR UPDATE SKIP LOCKED`, d.buyerSupport).Scan(&key, &purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	var recipient string
	if purpose == "buyer_support" {
		err = tx.QueryRow(ctx, `SELECT v.recipient FROM billing.buyer_support_contact v
		  JOIN billing.buyer_support_cases c ON c.id=v.case_id
		  WHERE v.challenge_key=$1 AND c.state='approved' AND c.approved_until>now()
		  AND 2=(SELECT count(*) FROM auth.users u JOIN auth.buyer_support_staff a ON a.user_id=u.id
		    WHERE u.id IN (c.first_reviewer,c.second_reviewer) AND u.is_active AND u.is_superuser AND a.active AND a.can_approve)`, key).Scan(&recipient)
	} else {
		err = tx.QueryRow(ctx, `SELECT o.original_email FROM billing.guest_recoverable_orders o
		  JOIN billing.guest_purchase_challenges c ON c.mailbox_key=o.mailbox_key
		  WHERE o.mailbox_key=$1 AND o.created_at<=c.created_at
		    AND EXISTS(SELECT 1 FROM billing.guest_recoverable_tickets t WHERE t.order_id=o.id)
		  ORDER BY o.id DESC LIMIT 1`, key).Scan(&recipient)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var suppressed bool
	recipientDigest := recipientHash(recipient)
	if recipient != "" {
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notifications.email_suppressions WHERE recipient_sha256=$1)`,
			recipientDigest).Scan(&suppressed)
		if err != nil {
			return false, err
		}
	}
	if recipient == "" || suppressed {
		if _, err := tx.Exec(ctx, `UPDATE billing.guest_purchase_challenges SET delivery_status='unavailable'
		  WHERE mailbox_key=$1`, key); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}

	code, digest, err := newEmailChallenge()
	if err != nil {
		return false, err
	}
	attempt := uuid.New()
	if _, err = tx.Exec(ctx, `UPDATE billing.guest_purchase_challenges SET challenge_hash=$2,attempt_id=$3,
	  delivery_status='sending',lease_until=now()+interval '2 minutes' WHERE mailbox_key=$1`,
		key, digest[:], attempt); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO billing.guest_purchase_send_attempts(id,recipient_sha256,status)
	  VALUES($1,$2,'sending')`, attempt, recipientDigest); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	var messageID string
	var sendErr error
	if purpose == "buyer_support" {
		sender, ok := d.sender.(buyerSupportChallengeSender)
		if !ok {
			sendErr = sendFailure(SendDefinitive, "buyer_support_sender_unavailable")
		} else {
			messageID, sendErr = sender.SendBuyerSupportChallenge(recipient, code, attempt)
		}
	} else {
		messageID, sendErr = d.sender.SendGuestPurchaseChallenge(recipient, code, attempt)
	}
	outcome := "accepted"
	if sendErr != nil || messageID == "" {
		outcome, messageID = "acceptance_unknown", ""
		var failure *SendFailure
		if errors.As(sendErr, &failure) && (failure.Kind == SendDefinitive || failure.Kind == SendRetrySafe) {
			outcome = "rejected"
		}
	}
	_, err = d.pool.Exec(ctx, `WITH sent AS (
	  UPDATE billing.guest_purchase_send_attempts
	  SET status=CASE WHEN status='sending' THEN $2 ELSE status END,message_id=COALESCE(message_id,NULLIF($3,''))
	  WHERE id=$1 RETURNING id,status
	) UPDATE billing.guest_purchase_challenges c SET delivery_status=sent.status,lease_until=NULL
	  FROM sent WHERE c.attempt_id=sent.id`, attempt, outcome, messageID)
	return true, err
}

func (d *GuestPurchaseDispatcher) Maintain(ctx context.Context) error {
	statements := []string{
		`WITH held AS (
		  UPDATE billing.guest_purchase_send_attempts a SET status='acceptance_unknown'
		  FROM billing.guest_purchase_challenges c WHERE c.attempt_id=a.id
		    AND a.status='sending' AND c.delivery_status='sending' AND c.lease_until<=now()
		  RETURNING a.id
		) UPDATE billing.guest_purchase_challenges c SET delivery_status='acceptance_unknown',lease_until=NULL
		   FROM held WHERE c.attempt_id=held.id`,
		`DELETE FROM billing.guest_purchase_sessions WHERE expires_at<=now()`,
		`DELETE FROM billing.guest_purchase_challenges WHERE expires_at<now()-interval '1 day' AND delivery_status<>'sending'`,
		`DELETE FROM billing.guest_purchase_send_attempts WHERE created_at<now()-interval '30 days'`,
	}
	if d.buyerSupport {
		statements = append(statements, `UPDATE billing.buyer_support_meetings
		  SET join_url=NULL WHERE ends_at<=now() AND join_url IS NOT NULL`)
		statements = append(statements, `DELETE FROM billing.buyer_support_contact v
		  USING billing.guest_purchase_challenges c WHERE c.mailbox_key=v.challenge_key
		  AND c.expires_at<=now() AND c.delivery_status<>'sending'`)
	}
	for _, statement := range statements {
		if _, err := d.pool.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (o *TicketEmailOutbox) recordGuestPurchaseSESEvent(ctx context.Context, event *SESEvent, next string) error {
	tx, err := o.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var previous, expectedDigest string
	var previousMessage *string
	err = tx.QueryRow(ctx, `SELECT status,recipient_sha256,message_id
	  FROM billing.guest_purchase_send_attempts WHERE id=$1 FOR UPDATE`, event.AttemptID).Scan(&previous, &expectedDigest, &previousMessage)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42P01") {
		return ErrUntrackedSESEvent
	}
	if err != nil {
		return err
	}
	if (previousMessage != nil && *previousMessage != event.Mail.MessageID) ||
		len(event.Mail.Destination) != 1 || recipientHash(event.Mail.Destination[0]) != expectedDigest {
		return errors.New("guest purchase feedback identity mismatch")
	}
	if event.EventType == "Bounce" || event.EventType == "Complaint" {
		affected := affectedRecipients(event)
		matches := event.EventType == "Complaint" && len(affected) == 0
		for _, address := range affected {
			matches = matches || recipientHash(address) == expectedDigest
		}
		if !matches {
			return errors.New("guest purchase feedback recipient mismatch")
		}
	}
	if shouldAdvanceJob(previous, next, true) {
		previous = next
	}
	_, err = tx.Exec(ctx, `WITH feedback AS (
	  UPDATE billing.guest_purchase_send_attempts SET status=$2,message_id=COALESCE(message_id,$3)
	  WHERE id=$1 RETURNING id,status
	) UPDATE billing.guest_purchase_challenges c SET delivery_status=feedback.status,lease_until=NULL
	  FROM feedback WHERE c.attempt_id=feedback.id`, event.AttemptID, previous, event.Mail.MessageID)
	if err != nil {
		return err
	}
	if event.EventType == "Complaint" || (event.EventType == "Bounce" && event.Bounce.BounceType == "Permanent") {
		if !strings.HasSuffix(strings.ToLower(event.Mail.Destination[0]), "@simulator.amazonses.com") {
			reason := "bounce"
			if event.EventType == "Complaint" {
				reason = "complaint"
			}
			_, err = tx.Exec(ctx, `INSERT INTO notifications.email_suppressions(recipient_sha256,reason)
			  VALUES($1,$2) ON CONFLICT (recipient_sha256) DO UPDATE SET reason=EXCLUDED.reason,updated_at=now()
			  WHERE email_suppressions.reason='bounce' AND EXCLUDED.reason='complaint'`, expectedDigest, reason)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

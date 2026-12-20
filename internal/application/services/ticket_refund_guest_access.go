package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The Server sends a challenge once to the original purchase mailbox. It
// stores only hashes and an opaque SES attempt ID; the email body is transient.
type RefundGuestChallengeSender interface {
	SendRefundGuestChallenge(recipient, code string, attemptID uuid.UUID) (string, error)
}

func (s *TicketRefundRequestService) SetGuestChallengeSender(sender RefundGuestChallengeSender) {
	s.challengeSender = sender
}

func randomRefundSecret() (string, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes[:]), nil
}

// StartGuestAccess deliberately returns the same result for unknown folios,
// wrong addresses, registered orders and rate-limited requests. It sends only
// to the original guest checkout address, at most three times per hour.
func (s *TicketRefundRequestService) StartGuestAccess(ctx context.Context, folio, emailAddress string) error {
	if s == nil || s.tickets == nil || s.challengeSender == nil {
		return ErrTicketRefundUnavailable
	}
	requestUUID, err := uuid.Parse(folio)
	if err != nil || requestUUID.String() != folio || len(emailAddress) > 320 {
		return nil
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var requestID int64
	var originalEmail string
	var customerID *int64
	err = tx.QueryRow(ctx, `SELECT r.id,o.customer_email::text,o.customer_id
		FROM billing.refund_requests r JOIN billing.orders o ON o.id=r.order_id
		WHERE r.public_uuid=$1`, requestUUID).Scan(&requestID, &originalEmail, &customerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	actual := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(emailAddress))))
	expected := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(originalEmail))))
	if customerID != nil || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
		return nil
	}
	var suppressed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notifications.email_suppressions
		WHERE recipient_sha256=$1)`, hex.EncodeToString(expected[:])).Scan(&suppressed); err != nil {
		return err
	}
	if suppressed {
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.refund_guest_access(request_id)
		VALUES($1) ON CONFLICT(request_id) DO NOTHING`, requestID)
	if err != nil {
		return err
	}
	var windowAt, updatedAt time.Time
	var windowCount int
	if err := tx.QueryRow(ctx, `SELECT challenge_window_at,challenge_window_count,updated_at
		FROM billing.refund_guest_access WHERE request_id=$1 FOR UPDATE`, requestID).Scan(&windowAt, &windowCount, &updatedAt); err != nil {
		return err
	}
	now := time.Now().UTC()
	if now.Sub(windowAt) >= time.Hour {
		windowAt = now
		windowCount = 0
	}
	if windowCount >= 3 || (windowCount > 0 && now.Sub(updatedAt) < time.Minute) {
		return nil
	}
	code, err := randomRefundSecret()
	if err != nil {
		return err
	}
	codeHash := sha256.Sum256([]byte(code))
	attemptID := uuid.New()
	_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_hash=$2,
		challenge_attempt_id=$3,challenge_message_id=NULL,challenge_delivery_status='pending',
		challenge_expires_at=now()+interval '15 minutes',challenge_attempts=0,
		challenge_window_at=$4,challenge_window_count=$5,access_hash=NULL,
		access_expires_at=NULL,access_uses=0,updated_at=now() WHERE request_id=$1`,
		requestID, codeHash[:], attemptID, windowAt, windowCount+1)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	messageID, sendErr := s.challengeSender.SendRefundGuestChallenge(originalEmail, code, attemptID)
	status := "accepted"
	if sendErr != nil || messageID == "" {
		status = "acceptance_unknown"
		messageID = ""
	}
	// A lost DB update still cannot trigger a second automatic send. SES feedback
	// can recover a missing message ID via the attempt tag.
	return s.recordGuestChallengeSend(ctx, attemptID, status, messageID)
}

func (s *TicketRefundRequestService) recordGuestChallengeSend(ctx context.Context, attemptID uuid.UUID, status, messageID string) error {
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access
		SET challenge_delivery_status=$2,challenge_message_id=NULLIF($3,'')
		WHERE challenge_attempt_id=$1 AND challenge_delivery_status='pending'`, attemptID, status, messageID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// VerifyGuestAccess consumes the email challenge and issues a request-scoped,
// 30-minute read token. Five wrong tries invalidate the challenge.
func (s *TicketRefundRequestService) VerifyGuestAccess(ctx context.Context, folio, code string) (string, error) {
	if s == nil || s.tickets == nil || len(code) != 43 {
		return "", ErrTicketRefundUnavailable
	}
	requestUUID, err := uuid.Parse(folio)
	if err != nil || requestUUID.String() != folio {
		return "", ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var requestID int64
	var expected []byte
	var expires *time.Time
	var attempts int
	err = tx.QueryRow(ctx, `SELECT a.request_id,a.challenge_hash,a.challenge_expires_at,a.challenge_attempts
		FROM billing.refund_guest_access a JOIN billing.refund_requests r ON r.id=a.request_id
		WHERE r.public_uuid=$1 FOR UPDATE OF a`, requestUUID).Scan(&requestID, &expected, &expires, &attempts)
	if err != nil {
		return "", ErrTicketRefundUnavailable
	}
	if attempts >= 5 || expires == nil || !time.Now().Before(*expires) || len(expected) != sha256.Size {
		return "", ErrTicketRefundUnavailable
	}
	actual := sha256.Sum256([]byte(code))
	if subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
		_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_attempts=challenge_attempts+1
			WHERE request_id=$1`, requestID)
		if err != nil {
			return "", err
		}
		if err = tx.Commit(ctx); err != nil {
			return "", err
		}
		return "", ErrTicketRefundUnavailable
	}
	token, err := randomRefundSecret()
	if err != nil {
		return "", err
	}
	tokenHash := sha256.Sum256([]byte(token))
	_, err = tx.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_hash=NULL,
		challenge_expires_at=NULL,access_hash=$2,access_expires_at=now()+interval '30 minutes',
		access_uses=0,updated_at=now() WHERE request_id=$1`, requestID, tokenHash[:])
	if err != nil {
		return "", err
	}
	return token, tx.Commit(ctx)
}

func (s *TicketRefundRequestService) requireGuestAccessTokenTx(ctx context.Context, tx pgx.Tx, requestUUID uuid.UUID, token string) error {
	if len(token) != 43 {
		return ErrTicketRefundUnavailable
	}
	hash := sha256.Sum256([]byte(token))
	tag, err := tx.Exec(ctx, `UPDATE billing.refund_guest_access a SET access_uses=access_uses+1
		FROM billing.refund_requests r,billing.orders o WHERE r.id=a.request_id AND r.public_uuid=$1
		AND o.id=r.order_id AND o.customer_id IS NULL
		AND a.access_hash=$2 AND a.access_expires_at>now() AND a.access_uses<20`, requestUUID, hash[:])
	if err != nil || tag.RowsAffected() != 1 {
		return ErrTicketRefundUnavailable
	}
	return nil
}

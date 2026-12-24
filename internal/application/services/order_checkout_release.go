package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CheckCheckoutAttemptRelease reveals no order information. A separate
// browser-shared capability can only answer whether a new checkout is safe.
// No order means false: a CreateOrder request could still be in flight.
func (s *OrderService) CheckCheckoutAttemptRelease(ctx context.Context, attemptText, recoveryKey string) (bool, error) {
	attemptID, err := uuid.Parse(attemptText)
	keyBytes, keyErr := base64.RawURLEncoding.DecodeString(recoveryKey)
	if err != nil || attemptID.Version() != 4 || keyErr != nil || len(keyBytes) != 32 || len(recoveryKey) != 43 {
		return false, nil
	}
	keyHash := sha256.Sum256([]byte(recoveryKey))
	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return false, fmt.Errorf("start checkout release check: %w", err)
	}
	defer tx.Rollback(ctx)
	var orderID int64
	var statusText, paymentStatus, storedHash string
	err = tx.QueryRow(ctx, `
		SELECT id,status::text,payment_status,COALESCE(metadata->>'checkout_recovery_sha256','')
		FROM billing.orders WHERE metadata->>'checkout_attempt_id'=$1 FOR UPDATE
	`, attemptID.String()).Scan(&orderID, &statusText, &paymentStatus, &storedHash)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load checkout release state: %w", err)
	}
	storedBytes, decodeErr := hex.DecodeString(storedHash)
	if decodeErr != nil || subtle.ConstantTimeCompare(storedBytes, keyHash[:]) != 1 {
		return false, nil
	}
	if statusText == "completed" && paymentStatus == "paid" {
		return true, nil
	}
	// Only the reservation worker can make an abandoned order safe by expiring
	// every reserved ticket after provider reconciliation. A failed callback
	// alone is insufficient because its intent may remain reusable at Stripe.
	var totalTickets, expiredTickets, unconfirmedPayments, confirmedCancellations int
	err = tx.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM ticketing.tickets WHERE order_id=$1),
			(SELECT count(*) FROM ticketing.tickets WHERE order_id=$1 AND status='expired'),
			(SELECT count(*) FROM billing.payments WHERE order_id=$1 AND
				(cancelled_at IS NULL OR status='completed')),
			(SELECT count(*) FROM billing.payments WHERE order_id=$1 AND
				status='failed' AND cancelled_at IS NOT NULL)
	`, orderID).Scan(&totalTickets, &expiredTickets, &unconfirmedPayments, &confirmedCancellations)
	if err != nil {
		return false, fmt.Errorf("check reservation and payment settlement: %w", err)
	}
	// No payment row is ambiguous: Stripe might have accepted intent creation
	// before the DB commit failed. Require a recorded provider-confirmed cancel.
	return totalTickets > 0 && expiredTickets == totalTickets && unconfirmedPayments == 0 && confirmedCancellations > 0 &&
		statusText != "completed" && statusText != "disputed" && statusText != "chargeback" &&
		paymentStatus != "paid", nil
}

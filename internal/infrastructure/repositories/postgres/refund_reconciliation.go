package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

// ReconcileStripeRefund records a signed provider refund before any financial
// or ticket transition. Only a signed refund linked to a processing request
// may revoke the selected tickets. Unknown provider refunds remain review cases.
func (r *PaymentRepository) ReconcileStripeRefund(ctx context.Context, input repository.StripeRefund) error {
	if !strings.HasPrefix(input.ID, "re_") || !strings.HasPrefix(input.PaymentIntentID, "pi_") ||
		input.AmountMinor <= 0 || !strings.EqualFold(input.Currency, "MXN") {
		return fmt.Errorf("refund has invalid identity, amount or unsupported currency")
	}
	if input.Status != "pending" && input.Status != "requires_action" &&
		input.Status != "succeeded" && input.Status != "failed" && input.Status != "canceled" {
		return fmt.Errorf("refund has unrecognized provider status")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `SELECT id,order_id,round(amount*100)::bigint,currency::text,status
		FROM billing.payments WHERE provider_transaction_id=$1 FOR UPDATE`, input.PaymentIntentID)
	if err != nil {
		return err
	}
	var paymentID, orderID, paidMinor int64
	var currency, paymentStatus string
	count := 0
	for rows.Next() {
		count++
		if count == 1 {
			err = rows.Scan(&paymentID, &orderID, &paidMinor, &currency, &paymentStatus)
		} else {
			var id, oid, amount int64
			var cur, status string
			err = rows.Scan(&id, &oid, &amount, &cur, &status)
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	if count != 1 || !strings.EqualFold(currency, input.Currency) || input.AmountMinor > paidMinor {
		return fmt.Errorf("refund does not match one local payment")
	}
	var orderStatus string
	if err = tx.QueryRow(ctx, `SELECT status::text FROM billing.orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&orderStatus); err != nil {
		return err
	}
	var refundID, oldPaymentID, oldOrderID, oldMinor int64
	var oldCurrency, oldStatus string
	err = tx.QueryRow(ctx, `SELECT id,payment_id,order_id,round(refund_amount*100)::bigint,currency::text,status
		FROM billing.refunds WHERE provider_refund_id=$1 FOR UPDATE`, input.ID).
		Scan(&refundID, &oldPaymentID, &oldOrderID, &oldMinor, &oldCurrency, &oldStatus)
	if err != nil && err != pgx.ErrNoRows {
		return err
	}
	if err == nil && (oldPaymentID != paymentID || oldOrderID != orderID || oldMinor != input.AmountMinor || !strings.EqualFold(oldCurrency, currency)) {
		return fmt.Errorf("provider refund identity changed its local payment or amount")
	}
	providerStatus := input.Status
	if providerStatus == "requires_action" {
		providerStatus = "pending"
	}
	if providerStatus == "canceled" {
		providerStatus = "failed"
	}
	if refundID == 0 {
		err = tx.QueryRow(ctx, `INSERT INTO billing.refunds
			(payment_id,order_id,refund_amount,currency,status,provider_refund_id,refund_reason)
			VALUES ($1,$2,$3::numeric/100,$4,$5,$6,$7) RETURNING id`,
			paymentID, orderID, input.AmountMinor, currency, providerStatus, input.ID, input.Reason).Scan(&refundID)
		if err != nil {
			return err
		}
	} else if oldStatus == "succeeded" && providerStatus != "succeeded" {
		// An older pending/failed event cannot reverse a settled refund.
		return tx.Commit(ctx)
	} else if oldStatus == "failed" && providerStatus == "succeeded" && !input.ProviderReadVerified {
		return fmt.Errorf("failed provider refund cannot later succeed without review")
	} else if oldStatus != providerStatus {
		_, err = tx.Exec(ctx, `UPDATE billing.refunds SET status=$2 WHERE id=$1`, refundID, providerStatus)
		if err != nil {
			return err
		}
	}
	// The Stripe metadata is only a routing hint. The signed event still has
	// to match a processing request, its payment, amount and frozen ticket set.
	var requestID *int64
	if err = tx.QueryRow(ctx, "SELECT request_id FROM billing.refunds WHERE id=$1", refundID).Scan(&requestID); err != nil {
		return err
	}
	if input.RequestPublicID != "" {
		parsed, parseErr := uuid.Parse(input.RequestPublicID)
		if parseErr != nil {
			return fmt.Errorf("provider refund has invalid OSMI request reference")
		}
		var claimedID int64
		if err = tx.QueryRow(ctx, "SELECT id FROM billing.refund_requests WHERE public_uuid=$1 FOR UPDATE", parsed).Scan(&claimedID); err != nil {
			return fmt.Errorf("provider refund request is unknown: %w", err)
		}
		if requestID != nil && *requestID != claimedID {
			return fmt.Errorf("provider refund conflicts with an existing request association")
		}
		if requestID == nil {
			if _, err = tx.Exec(ctx, "UPDATE billing.refunds SET request_id=$2 WHERE id=$1", refundID, claimedID); err != nil {
				return err
			}
			requestID = &claimedID
		}
	}
	var requestStatus string
	if requestID != nil {
		var reqPaymentID, reqOrderID, reqAmount int64
		if err = tx.QueryRow(ctx, "SELECT payment_id,order_id,coalesce(customer_refund_minor,0),status FROM billing.refund_requests WHERE id=$1 FOR UPDATE", *requestID).
			Scan(&reqPaymentID, &reqOrderID, &reqAmount, &requestStatus); err != nil {
			return err
		}
		if reqPaymentID != paymentID || reqOrderID != orderID || reqAmount != input.AmountMinor {
			return fmt.Errorf("provider refund does not match the frozen request")
		}
	}
	if providerStatus != "succeeded" {
		if providerStatus == "failed" {
			if _, err = tx.Exec(ctx, "UPDATE billing.refunds SET reconciliation_status='failed' WHERE id=$1", refundID); err != nil {
				return err
			}
			if requestID != nil && requestStatus == "processing" {
				// A provider failure is not a reason to reopen entry automatically.
				// Keep the hold until the financial outcome is independently checked.
				if _, err = tx.Exec(ctx, "UPDATE billing.refund_requests SET status='review_required',updated_at=now() WHERE id=$1", *requestID); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "INSERT INTO billing.refund_request_audit (request_id,from_status,to_status,provider_event_id,note) VALUES ($1,'processing','review_required',$2,'Provider failure; hold retained pending independent verification')", *requestID, input.ID); err != nil {
					return err
				}
				if err = tx.Commit(ctx); err != nil {
					return err
				}
				return repository.ErrRefundReviewRequired
			}
			if requestID != nil && requestStatus == "review_required" {
				if err = tx.Commit(ctx); err != nil {
					return err
				}
				return repository.ErrRefundReviewRequired
			}
		}
		return tx.Commit(ctx)
	}
	var refundedMinor int64
	if err = tx.QueryRow(ctx, "SELECT coalesce(round(sum(refund_amount)*100)::bigint,0) FROM billing.refunds WHERE payment_id=$1 AND status='succeeded'", paymentID).Scan(&refundedMinor); err != nil {
		return err
	}
	if refundedMinor > paidMinor {
		return fmt.Errorf("provider refunds exceed the original payment")
	}
	financialStatus := "partially_refunded"
	if refundedMinor == paidMinor {
		financialStatus = "refunded"
	}
	if _, err = tx.Exec(ctx, "UPDATE billing.payments SET status=$2::text,refunded_at=CASE WHEN $2::text='refunded' THEN coalesce(refunded_at,now()) ELSE refunded_at END WHERE id=$1", paymentID, financialStatus); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE billing.orders SET payment_status=$2 WHERE id=$1", orderID, financialStatus); err != nil {
		return err
	}
	review := func(note string) error {
		if _, reviewErr := tx.Exec(ctx, "UPDATE billing.refunds SET reconciliation_status='review_required',reconciliation_note=$2,completed_at=coalesce(completed_at,now()) WHERE id=$1", refundID, note); reviewErr != nil {
			return reviewErr
		}
		if reviewErr := tx.Commit(ctx); reviewErr != nil {
			return reviewErr
		}
		return repository.ErrRefundReviewRequired
	}
	if requestID == nil {
		return review("No verified OSMI ticket-level request")
	}
	if requestStatus == "succeeded" {
		var reconciled string
		if err = tx.QueryRow(ctx, "SELECT reconciliation_status FROM billing.refunds WHERE id=$1", refundID).Scan(&reconciled); err != nil {
			return err
		}
		if reconciled == "reconciled" {
			return tx.Commit(ctx)
		}
		return review("Request succeeded but refund ledger was not reconciled")
	}
	if requestStatus != "processing" {
		return review("Refund request is not in processing state")
	}
	rows, err = tx.Query(ctx, `SELECT t.id,t.status::text,rt.amount_minor,h.request_id,s.paid_minor
		FROM billing.refund_request_tickets rt
		JOIN ticketing.tickets t ON t.id=rt.ticket_id
		LEFT JOIN billing.refund_ticket_holds h ON h.ticket_id=t.id
		LEFT JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=t.order_id
		WHERE rt.request_id=$1 AND t.order_id=$2 ORDER BY t.id FOR UPDATE OF t`, *requestID, orderID)
	if err != nil {
		return err
	}
	var ticketIDs []int64
	var selectedMinor int64
	var invalidSelection bool
	for rows.Next() {
		var ticketID, amount int64
		var ticketStatus string
		var holdID, paidTicketMinor *int64
		if err = rows.Scan(&ticketID, &ticketStatus, &amount, &holdID, &paidTicketMinor); err != nil {
			break
		}
		ticketIDs = append(ticketIDs, ticketID)
		selectedMinor += amount
		if ticketStatus != "sold" || holdID == nil || *holdID != *requestID ||
			paidTicketMinor == nil || *paidTicketMinor != amount {
			invalidSelection = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	if len(ticketIDs) == 0 || selectedMinor != input.AmountMinor || invalidSelection {
		return review("Selected tickets, hold or amount need manual verification")
	}
	for _, ticketID := range ticketIDs {
		tag, updateErr := tx.Exec(ctx, "UPDATE ticketing.tickets SET status='refunded',refunded_at=coalesce(refunded_at,now()),updated_at=now() WHERE id=$1 AND status='sold'", ticketID)
		if updateErr != nil {
			return updateErr
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("selected ticket changed during refund reconciliation")
		}
	}
	// Keep capacity reserved. Resale requires a separate event-level eligibility
	// decision; a cancelled, started or restricted event must never gain stock.
	if _, err = tx.Exec(ctx, "DELETE FROM billing.refund_ticket_holds WHERE request_id=$1", *requestID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE billing.refund_requests SET status='succeeded',completed_at=now(),updated_at=now() WHERE id=$1 AND status='processing'", *requestID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO billing.refund_request_audit (request_id,from_status,to_status,provider_event_id,note) VALUES ($1,'processing','succeeded',$2,'Selected ticket credentials revoked')", *requestID, input.ID); err != nil {
		return err
	}
	if financialStatus == "refunded" && (orderStatus == "completed" || orderStatus == "pending") {
		var remaining, unresolved int
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM ticketing.tickets WHERE order_id=$1 AND status NOT IN ('refunded','cancelled','expired')", orderID).Scan(&remaining); err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM billing.refunds WHERE order_id=$1 AND reconciliation_status='review_required'", orderID).Scan(&unresolved); err != nil {
			return err
		}
		if remaining == 0 && unresolved == 0 {
			if _, err = tx.Exec(ctx, "UPDATE billing.orders SET status='refunded',refunded_at=coalesce(refunded_at,now()) WHERE id=$1", orderID); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE billing.refunds SET reconciliation_status='reconciled',reconciliation_note=NULL,completed_at=coalesce(completed_at,now()),reconciled_at=coalesce(reconciled_at,now()) WHERE id=$1", refundID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

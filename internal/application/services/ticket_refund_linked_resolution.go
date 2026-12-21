package services

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

// TicketRefundProviderLister must return every page for this PaymentIntent or
// an error. An incomplete result is never evidence that a refund is absent.
type TicketRefundProviderLister interface {
	ListRefundsForPaymentIntent(context.Context, string) ([]repository.StripeRefund, error)
}

// ResolveLinkedRefund reads Stripe only. It never creates another refund.
// Unknown, conflicting and pending outcomes keep the selected QR held and the
// assigned review case open. A verified provider failure can release only the
// selected hold; a verified success follows the existing settlement path.
func (s *TicketRefundRequestService) ResolveLinkedRefund(ctx context.Context, folio, explanation string) error {
	if s == nil || s.tickets == nil || s.reconciler == nil {
		return ErrTicketRefundUnavailable
	}
	inspector, canInspect := s.provider.(TicketRefundInspector)
	lister, canList := s.provider.(TicketRefundProviderLister)
	requestUUID, parseErr := uuid.Parse(folio)
	explanation = strings.TrimSpace(explanation)
	if !canInspect || !canList ||
		parseErr != nil || requestUUID.String() != folio || len(explanation) < 10 || len(explanation) > 500 {
		return ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	if _, err := s.adminID(ctx, tx); err != nil {
		tx.Rollback(ctx)
		return ErrTicketRefundUnavailable
	}
	var paymentIntent, requestStatus, currency string
	var amount int64
	err = tx.QueryRow(ctx, `SELECT p.provider_transaction_id,r.status,o.currency::text,
		r.customer_refund_minor FROM billing.refund_requests r
		JOIN billing.payments p ON p.id=r.payment_id
		JOIN billing.orders o ON o.id=r.order_id WHERE r.public_uuid=$1`, requestUUID).
		Scan(&paymentIntent, &requestStatus, &currency, &amount)
	if err != nil || (requestStatus != "processing" && requestStatus != "review_required") ||
		!strings.HasPrefix(paymentIntent, "pi_") || amount <= 0 {
		tx.Rollback(ctx)
		return ErrTicketRefundUnavailable
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	items, err := lister.ListRefundsForPaymentIntent(ctx, paymentIntent)
	if err != nil {
		return s.holdRefundForReview(ctx, requestUUID)
	}
	var matched *repository.StripeRefund
	for i := range items {
		if items[i].PaymentIntentID != paymentIntent {
			return s.holdRefundForReview(ctx, requestUUID)
		}
		if items[i].RequestPublicID == folio {
			if matched != nil {
				return s.holdRefundForReview(ctx, requestUUID)
			}
			matched = &items[i]
		}
	}
	if matched == nil {
		// No row on a current read is not sufficient proof to release a QR.
		return s.holdRefundForReview(ctx, requestUUID)
	}
	verified, err := inspector.RetrieveRefund(ctx, matched.ID)
	if err != nil || verified.ID != matched.ID || verified.PaymentIntentID != paymentIntent ||
		verified.RequestPublicID != folio || verified.AmountMinor != amount ||
		!strings.EqualFold(verified.Currency, currency) {
		return s.holdRefundForReview(ctx, requestUUID)
	}
	if err := s.holdRefundForReview(ctx, requestUUID); !errors.Is(err, repository.ErrRefundReviewRequired) {
		return err
	}
	verified.ProviderReadVerified = true
	switch verified.Status {
	case "succeeded":
		if requestStatus == "review_required" {
			if err := s.reopenVerifiedRefund(ctx, requestUUID, explanation); err != nil {
				return err
			}
		}
		if err := s.reconciler.ReconcileStripeRefund(ctx, verified); err != nil {
			return repository.ErrRefundReviewRequired
		}
		return nil
	case "failed", "canceled":
		return s.settleVerifiedFailedRefund(ctx, requestUUID, verified, explanation)
	default:
		return repository.ErrRefundReviewRequired
	}
}

func (s *TicketRefundRequestService) reopenVerifiedRefund(ctx context.Context, id uuid.UUID, explanation string) error {
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return ErrTicketRefundUnavailable
	}
	tag, err := tx.Exec(ctx, `UPDATE billing.refund_requests SET status='processing',updated_at=now()
		WHERE public_uuid=$1 AND status='review_required'`, id)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrTicketRefundUnavailable
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.refund_request_audit
		(request_id,from_status,to_status,actor_user_id,note)
		SELECT id,'review_required','processing',$2,$3 FROM billing.refund_requests WHERE public_uuid=$1`,
		id, actorID, "Provider success inspected by administrator: "+explanation)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *TicketRefundRequestService) settleVerifiedFailedRefund(ctx context.Context, id uuid.UUID, refund repository.StripeRefund, explanation string) error {
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return ErrTicketRefundUnavailable
	}
	var requestID, paymentID, orderID, amount int64
	var status, paymentIntent, currency string
	err = tx.QueryRow(ctx, `SELECT r.id,r.payment_id,r.order_id,r.customer_refund_minor,r.status,
		p.provider_transaction_id,o.currency::text FROM billing.refund_requests r
		JOIN billing.payments p ON p.id=r.payment_id JOIN billing.orders o ON o.id=r.order_id
		WHERE r.public_uuid=$1 FOR UPDATE OF p,o,r`, id).
		Scan(&requestID, &paymentID, &orderID, &amount, &status, &paymentIntent, &currency)
	if err != nil || (status != "processing" && status != "review_required") ||
		refund.PaymentIntentID != paymentIntent || refund.AmountMinor != amount ||
		!strings.EqualFold(refund.Currency, currency) || refund.RequestPublicID != id.String() {
		return ErrTicketRefundUnavailable
	}
	var existingID *int64
	err = tx.QueryRow(ctx, `SELECT id FROM billing.refunds WHERE request_id=$1 FOR UPDATE`, requestID).Scan(&existingID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if existingID != nil {
		var existingProvider, existingStatus string
		if err := tx.QueryRow(ctx, `SELECT provider_refund_id,status FROM billing.refunds WHERE id=$1`, *existingID).
			Scan(&existingProvider, &existingStatus); err != nil || existingProvider != refund.ID || existingStatus != "failed" {
			return ErrTicketRefundUnavailable
		}
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO billing.refunds
			(payment_id,order_id,refund_amount,currency,status,provider_refund_id,request_id,reconciliation_status)
			VALUES($1,$2,$3::numeric/100,$4,'failed',$5,$6,'reconciled')`,
			paymentID, orderID, amount, currency, refund.ID, requestID)
		if err != nil {
			return err
		}
	}
	rows, err := tx.Query(ctx, `SELECT t.id,t.status::text,t.checked_in_at IS NOT NULL,
		t.transferred_at IS NOT NULL,h.request_id,t.order_id,rt.amount_minor
		FROM billing.refund_request_tickets rt JOIN ticketing.tickets t ON t.id=rt.ticket_id
		LEFT JOIN billing.refund_ticket_holds h ON h.ticket_id=t.id
		WHERE rt.request_id=$1 ORDER BY t.id FOR UPDATE OF t`, requestID)
	if err != nil {
		return err
	}
	var selected int
	var invalid bool
	var selectedMinor int64
	for rows.Next() {
		var ticketID, ticketOrderID, ticketMinor int64
		var ticketStatus string
		var used, transferred bool
		var holdID *int64
		if err = rows.Scan(&ticketID, &ticketStatus, &used, &transferred, &holdID,
			&ticketOrderID, &ticketMinor); err != nil {
			break
		}
		selected++
		selectedMinor += ticketMinor
		if ticketStatus != "sold" || used || transferred || ticketOrderID != orderID ||
			ticketMinor <= 0 || holdID == nil || *holdID != requestID {
			invalid = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	if selected == 0 || selectedMinor != amount || invalid {
		return ErrTicketRefundUnavailable
	}
	if _, err = tx.Exec(ctx, `DELETE FROM billing.refund_ticket_holds WHERE request_id=$1`, requestID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM billing.refund_ticket_claims WHERE request_id=$1`, requestID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE billing.refund_requests SET status='failed',completed_at=now(),updated_at=now()
		WHERE id=$1 AND status IN ('processing','review_required')`, requestID); err != nil {
		return err
	}
	if existingID != nil {
		if _, err = tx.Exec(ctx, `UPDATE billing.refunds SET reconciliation_status='reconciled',reconciled_at=now()
			WHERE id=$1 AND status='failed'`, *existingID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO billing.refund_request_audit
		(request_id,from_status,to_status,actor_user_id,provider_event_id,note)
		VALUES($1,$2,'failed',$3,$4,$5)`, requestID, status, actorID, refund.ID,
		"Provider failure verified by administrator: "+explanation); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE billing.refund_review_cases SET status='resolved',resolved_at=now(),
		resolved_by=$2,resolution_source='admin_verified',resolution_note='Provider failure verified; selected holds released'
		WHERE request_id=$1 AND status='open'`, requestID, actorID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

package services

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

// TicketRefundInspector reads a refund from the provider. Manual resolution
// never creates another provider refund or trusts a caller-supplied status.
type TicketRefundInspector interface {
	RetrieveRefund(context.Context, string) (repository.StripeRefund, error)
}

// ResolveExternalRefund assigns a provider-confirmed external refund to exact
// tickets selected by an active administrator. It refuses transferred, used,
// held, already claimed or unpriced tickets; no amount-based guessing occurs.
func (s *TicketRefundRequestService) ResolveExternalRefund(ctx context.Context, providerRefundID string, ticketPublicIDs []string, explanation string) error {
	if s == nil || s.tickets == nil {
		return ErrTicketRefundUnavailable
	}
	inspector, ok := s.provider.(TicketRefundInspector)
	explanation = strings.TrimSpace(explanation)
	if !ok || len(providerRefundID) < 4 || len(providerRefundID) > 255 || !strings.HasPrefix(providerRefundID, "re_") ||
		len(ticketPublicIDs) == 0 || len(ticketPublicIDs) > 100 || len(explanation) < 10 || len(explanation) > 500 {
		return ErrTicketRefundUnavailable
	}
	ids := make([]uuid.UUID, 0, len(ticketPublicIDs))
	seen := make(map[uuid.UUID]bool, len(ticketPublicIDs))
	for _, raw := range ticketPublicIDs {
		id, err := uuid.Parse(raw)
		if err != nil || id.String() != raw || seen[id] {
			return ErrTicketRefundUnavailable
		}
		seen[id] = true
		ids = append(ids, id)
	}
	preflight, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	preflightActorID, err := s.adminID(ctx, preflight)
	if err != nil {
		preflight.Rollback(ctx)
		return ErrTicketRefundUnavailable
	}
	var assigned bool
	if err := preflight.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM billing.refund_review_cases c
		JOIN billing.refunds r ON r.id=c.refund_id
		WHERE r.provider_refund_id=$1 AND r.request_id IS NULL
		AND r.reconciliation_status='review_required' AND c.status='open'
		AND c.owner_user_id=$2)`, providerRefundID, preflightActorID).Scan(&assigned); err != nil || !assigned {
		preflight.Rollback(ctx)
		return ErrTicketRefundUnavailable
	}
	if err := preflight.Commit(ctx); err != nil {
		return err
	}
	verified, err := inspector.RetrieveRefund(ctx, providerRefundID)
	if err != nil || verified.ID != providerRefundID || verified.Status != "succeeded" ||
		verified.PaymentIntentID == "" || verified.AmountMinor <= 0 ||
		!strings.EqualFold(verified.Currency, "MXN") || verified.RequestPublicID != "" {
		return ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return ErrTicketRefundUnavailable
	}
	var paymentID, orderID int64
	if err := tx.QueryRow(ctx, `SELECT payment_id,order_id FROM billing.refunds WHERE provider_refund_id=$1`, providerRefundID).Scan(&paymentID, &orderID); err != nil {
		return ErrTicketRefundUnavailable
	}
	var paymentIntent string
	var paidMinor int64
	var paymentStatus string
	if err := tx.QueryRow(ctx, `SELECT provider_transaction_id,round(amount*100)::bigint,status FROM billing.payments WHERE id=$1 AND order_id=$2 FOR UPDATE`, paymentID, orderID).
		Scan(&paymentIntent, &paidMinor, &paymentStatus); err != nil || paymentIntent != verified.PaymentIntentID ||
		paidMinor < verified.AmountMinor || (paymentStatus != "partially_refunded" && paymentStatus != "refunded") {
		return ErrTicketRefundUnavailable
	}
	var refundedMinor int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(round(sum(refund_amount)*100)::bigint,0) FROM billing.refunds
		WHERE payment_id=$1 AND status='succeeded'`, paymentID).Scan(&refundedMinor); err != nil || refundedMinor > paidMinor {
		return ErrTicketRefundUnavailable
	}
	var orderStatus, orderPaymentStatus string
	if err := tx.QueryRow(ctx, `SELECT status::text,payment_status FROM billing.orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&orderStatus, &orderPaymentStatus); err != nil ||
		(orderPaymentStatus != "partially_refunded" && orderPaymentStatus != "refunded") {
		return ErrTicketRefundUnavailable
	}
	var refundID, refundMinor int64
	var refundStatus, reconciliationStatus, currency string
	var requestID *int64
	if err := tx.QueryRow(ctx, `SELECT id,round(refund_amount*100)::bigint,status,reconciliation_status,currency::text,request_id
		FROM billing.refunds WHERE provider_refund_id=$1 AND payment_id=$2 AND order_id=$3 FOR UPDATE`, providerRefundID, paymentID, orderID).
		Scan(&refundID, &refundMinor, &refundStatus, &reconciliationStatus, &currency, &requestID); err != nil ||
		refundMinor != verified.AmountMinor || refundStatus != "succeeded" || reconciliationStatus != "review_required" ||
		!strings.EqualFold(currency, verified.Currency) || requestID != nil {
		return ErrTicketRefundUnavailable
	}
	var reviewCaseID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM billing.refund_review_cases
		WHERE refund_id=$1 AND status='open' AND owner_user_id=$2 FOR UPDATE`, refundID, actorID).
		Scan(&reviewCaseID); err != nil {
		return ErrTicketRefundUnavailable
	}
	var prior int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.refund_ticket_allocations WHERE refund_id=$1`, refundID).Scan(&prior); err != nil || prior != 0 {
		return ErrTicketRefundUnavailable
	}
	rows, err := tx.Query(ctx, `SELECT t.id,t.status::text,t.order_id,t.transferred_at IS NOT NULL,s.paid_minor,
		EXISTS(SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=t.id),
		EXISTS(SELECT 1 FROM billing.refund_ticket_claims c WHERE c.ticket_id=t.id)
		FROM ticketing.tickets t LEFT JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=t.order_id
		WHERE t.public_uuid=ANY($1::uuid[]) ORDER BY t.id FOR UPDATE OF t`, ids)
	if err != nil {
		return err
	}
	var ticketIDs []int64
	var total int64
	invalid := false
	for rows.Next() {
		var ticketID, ticketOrderID int64
		var status string
		var transferred, held, claimed bool
		var amount *int64
		if err = rows.Scan(&ticketID, &status, &ticketOrderID, &transferred, &amount, &held, &claimed); err != nil {
			break
		}
		ticketIDs = append(ticketIDs, ticketID)
		if amount == nil || *amount <= 0 || status != "sold" || transferred || held || claimed || ticketOrderID != orderID {
			invalid = true
		} else {
			total += *amount
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	if invalid || len(ticketIDs) != len(ids) || total != refundMinor {
		return ErrTicketRefundUnavailable
	}
	for _, ticketID := range ticketIDs {
		tag, err := tx.Exec(ctx, `UPDATE ticketing.tickets SET status='refunded',refunded_at=coalesce(refunded_at,now()),updated_at=now()
			WHERE id=$1 AND status='sold' AND checked_in_at IS NULL`, ticketID)
		if err != nil || tag.RowsAffected() != 1 {
			return ErrTicketRefundUnavailable
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_ticket_allocations(refund_id,ticket_id,reviewed_by) VALUES ($1,$2,$3)`, refundID, ticketID, actorID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE billing.refunds SET reconciliation_status='reconciled',
		reconciliation_note=$2,reconciled_at=now(),updated_at=now() WHERE id=$1 AND reconciliation_status='review_required'`,
		refundID, fmt.Sprintf("Provider verified; ticket association reviewed: %s", explanation)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE billing.refund_review_cases
		SET status='resolved',resolved_at=now(),resolved_by=$2,
		resolution_source='admin_verified',resolution_note='Provider success and selected tickets verified'
		WHERE id=$1 AND status='open' AND owner_user_id=$2`, reviewCaseID, actorID); err != nil {
		return err
	}
	if orderStatus == "completed" {
		var remaining, unresolved int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ticketing.tickets WHERE order_id=$1 AND status NOT IN ('refunded','cancelled','expired')`, orderID).Scan(&remaining); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.refunds WHERE order_id=$1 AND reconciliation_status='review_required'`, orderID).Scan(&unresolved); err != nil {
			return err
		}
		if remaining == 0 && unresolved == 0 {
			if _, err := tx.Exec(ctx, `UPDATE billing.orders SET status='refunded',refunded_at=coalesce(refunded_at,now()) WHERE id=$1`, orderID); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

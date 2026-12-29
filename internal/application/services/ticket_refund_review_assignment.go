package services

import (
	"context"
	"strings"
)

// ClaimExternalRefundReview gives an active administrator individual
// responsibility for an external refund exception. It does not associate a
// ticket, release a QR, contact the provider or change any financial state.
// A different administrator may take over only after the owner is inactive.
func (s *TicketRefundRequestService) ClaimExternalRefundReview(ctx context.Context, providerRefundID, reason string) error {
	reason = strings.TrimSpace(reason)
	if s == nil || s.tickets == nil || !strings.HasPrefix(providerRefundID, "re_") ||
		len(providerRefundID) > 255 || len(reason) < 10 || len(reason) > 500 {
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
	var caseID int64
	var ownerID *int64
	err = tx.QueryRow(ctx, `SELECT c.id,c.owner_user_id
		FROM billing.refund_review_cases c
		JOIN billing.refunds r ON r.id=c.refund_id
		WHERE r.provider_refund_id=$1 AND r.request_id IS NULL
		AND r.reconciliation_status='review_required' AND c.status='open'
		FOR UPDATE OF c`, providerRefundID).Scan(&caseID, &ownerID)
	if err != nil {
		return ErrTicketRefundUnavailable
	}
	if ownerID != nil {
		if *ownerID == actorID {
			return tx.Commit(ctx)
		}
		// Read the owner's current authorization only after the case row lock.
		// A join evaluated before waiting for that lock can use a stale owner.
		var ownerAuthorized bool
		if err := tx.QueryRow(ctx, `SELECT is_active AND is_superuser FROM auth.users WHERE id=$1`, *ownerID).
			Scan(&ownerAuthorized); err != nil {
			return ErrTicketRefundUnavailable
		}
		if ownerAuthorized {
			return ErrTicketRefundUnavailable
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE billing.refund_review_cases SET owner_user_id=$2
		WHERE id=$1 AND status='open'`, caseID, actorID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO billing.refund_review_assignments
		(case_id,previous_owner_id,assigned_owner_id,assigned_by,reason)
		VALUES($1,$2,$3,$3,$4)`, caseID, ownerID, actorID, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

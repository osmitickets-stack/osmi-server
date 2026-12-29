package services

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *BuyerSupport) Decide(ctx context.Context, input BuyerSupportDecision) error {
	id, err := uuid.Parse(input.Folio)
	if err != nil || id == uuid.Nil || id.String() != input.Folio {
		return ErrBuyerSupportInput
	}
	switch input.Action {
	case "recommend", "approve":
		return s.reviewPayment(ctx, id, input)
	case "claim", "handoff", "wait", "reject", "revoke", "schedule", "escalate":
	default:
		return ErrBuyerSupportInput
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actor, err := currentSupportActor(ctx, tx)
	if err != nil {
		return err
	}
	row, err := lockSupportReview(ctx, tx, id)
	if err != nil {
		return err
	}
	switch input.Action {
	case "handoff":
		assignee, err := uuid.Parse(input.AssigneeID)
		if err != nil || assignee == uuid.Nil || assignee.String() != input.AssigneeID {
			return ErrBuyerSupportInput
		}
		if row.Owner == nil || *row.Owner != actor.ID || (row.State != "in_review" && row.State != "needs_verification") {
			return ErrBuyerSupportDenied
		}
		var newOwner int64
		err = tx.QueryRow(ctx, `SELECT u.id FROM auth.users u JOIN auth.buyer_support_staff m ON m.user_id=u.id
		  WHERE u.public_uuid=$1 AND u.is_active AND u.is_superuser AND m.active AND m.can_approve FOR SHARE OF u,m`, assignee).Scan(&newOwner)
		if err == pgx.ErrNoRows {
			return ErrBuyerSupportDenied
		}
		if err != nil {
			return err
		}
		if newOwner == actor.ID {
			return tx.Commit(ctx)
		}
		if err = removeSupportLinks(ctx, tx, id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET owner_id=$2,updated_at=now() WHERE id=$1`, id, newOwner); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO billing.buyer_support_audit(case_id,actor_id,assigned_to,action,reason)
		  VALUES($1,$2,$3,'assigned','delegated')`, id, actor.ID, newOwner); err != nil {
			return err
		}
	case "schedule":
		if err = s.scheduleSupport(ctx, tx, id, row, actor, input); err != nil {
			return err
		}
	case "escalate":
		if row.Owner == nil || *row.Owner != actor.ID || (row.State != "in_review" && row.State != "needs_verification" && row.State != "second_review") {
			return ErrBuyerSupportDenied
		}
		tag, err := tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET escalated_at=now(),updated_at=now()
		  WHERE id=$1 AND escalated_at IS NULL AND (event_soon_reported OR EXISTS(
		    SELECT 1 FROM ticketing.tickets t JOIN ticketing.events e ON e.id=t.event_id
		    WHERE t.order_id=buyer_support_cases.order_id AND e.starts_at BETWEEN now() AND now()+interval '24 hours'))`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			if err = supportAudit(ctx, tx, id, actor.ID, "escalated", "event_proximity"); err != nil {
				return err
			}
		}
	case "claim":
		if row.State != "received" && row.State != "in_review" && row.State != "needs_verification" {
			return ErrBuyerSupportDenied
		}
		if row.Owner != nil {
			if *row.Owner == actor.ID {
				return tx.Commit(ctx)
			}
			active, err := supportMemberActive(ctx, tx, *row.Owner)
			if err != nil {
				return err
			}
			if active {
				return ErrBuyerSupportDenied
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET owner_id=$2,
		  state=CASE WHEN state='received' THEN 'in_review' ELSE state END, updated_at=now() WHERE id=$1`, id, actor.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO billing.buyer_support_audit(case_id,actor_id,assigned_to,action,reason)
		  VALUES($1,$2,$2,'assigned','claimed')`, id, actor.ID); err != nil {
			return err
		}
	case "wait":
		if row.Owner == nil || *row.Owner != actor.ID || (row.State != "in_review" && row.State != "needs_verification") {
			return ErrBuyerSupportDenied
		}
		if row.State == "needs_verification" {
			return tx.Commit(ctx)
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET state='needs_verification', updated_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err = supportAudit(ctx, tx, id, actor.ID, "needs_verification", "verification_required"); err != nil {
			return err
		}
	case "reject":
		if !actor.Approve || (row.State != "in_review" && row.State != "needs_verification" && row.State != "second_review") {
			return ErrBuyerSupportDenied
		}
		if input.Outcome != "insufficient" && input.Outcome != "contradictory" && input.Outcome != "ineligible" {
			return ErrBuyerSupportInput
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET state='unverified',outcome=$2,updated_at=now() WHERE id=$1`, id, input.Outcome); err != nil {
			return err
		}
		if err = removeSupportLinks(ctx, tx, id); err != nil {
			return err
		}
		if err = supportAudit(ctx, tx, id, actor.ID, "unverified", input.Outcome); err != nil {
			return err
		}
	case "revoke":
		if !actor.Approve || (row.State != "approved" && row.State != "access_issued") {
			return ErrBuyerSupportDenied
		}
		if _, err = tx.Exec(ctx, `DELETE FROM billing.guest_purchase_sessions s USING billing.buyer_support_sessions b
		  WHERE b.case_id=$1 AND s.token_hash=b.token_hash`, id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM billing.guest_purchase_challenges g USING billing.buyer_support_contact c
		  WHERE c.case_id=$1 AND g.mailbox_key=c.challenge_key`, id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET state='revoked',outcome='authorization_revoked',updated_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err = removeSupportLinks(ctx, tx, id); err != nil {
			return err
		}
		if err = supportAudit(ctx, tx, id, actor.ID, "revoked", "authorization_revoked"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *BuyerSupport) reviewPayment(ctx context.Context, id uuid.UUID, input BuyerSupportDecision) error {
	ref, err := uuid.Parse(input.EvidenceRef)
	if err != nil || ref == uuid.Nil || ref.String() != input.EvidenceRef {
		return ErrBuyerSupportInput
	}
	if !supportEvidenceSufficient(input.EvidenceCategories) {
		return ErrBuyerSupportInput
	}
	var selected []uuid.UUID
	if input.Action == "recommend" {
		order, err := uuid.Parse(input.OrderID)
		if err != nil || order == uuid.Nil || order.String() != input.OrderID ||
			(input.Relation != "payer" && input.Relation != "authorized_recipient") ||
			len(input.TicketIDs) < 1 || len(input.TicketIDs) > 100 {
			return ErrBuyerSupportInput
		}
		seen := make(map[uuid.UUID]bool, len(input.TicketIDs))
		for _, raw := range input.TicketIDs {
			ticket, err := uuid.Parse(raw)
			if err != nil || ticket == uuid.Nil || ticket.String() != raw || seen[ticket] {
				return ErrBuyerSupportInput
			}
			seen[ticket] = true
			selected = append(selected, ticket)
		}
	}

	// Check permission and case state before provider IO, then check them
	// again in the write transaction, after the network call.
	before, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer before.Rollback(ctx)
	actor, err := currentSupportActor(ctx, before)
	if err != nil {
		return err
	}
	row, err := lockSupportReview(ctx, before, id)
	if err != nil {
		return err
	}
	if err = reviewPermitted(ctx, before, row, actor, input.Action); err != nil {
		return err
	}
	relation := input.Relation
	if input.Action == "approve" {
		relation = row.Relation
	}
	if (relation == "payer" && !slices.Contains(input.EvidenceCategories, "masked_payment_record")) ||
		(relation == "authorized_recipient" && !slices.Contains(input.EvidenceCategories, "authorization_record")) {
		return ErrBuyerSupportInput
	}
	if err = checkSupportMeeting(ctx, before, id, ref, actor.ID, input.Action); err != nil {
		return err
	}
	order := input.OrderID
	if input.Action == "approve" {
		order = ""
	}
	local, err := readSupportPayment(ctx, before, order, row.Order, row.Payment)
	if err != nil {
		return err
	}
	if err = before.Commit(ctx); err != nil {
		return err
	}
	if err = s.confirmProvider(ctx, local); err != nil {
		return err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	current, err := currentSupportActor(ctx, tx)
	if err != nil {
		return err
	}
	row, err = lockSupportReview(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = reviewPermitted(ctx, tx, row, current, input.Action); err != nil {
		return err
	}
	if err = checkSupportMeeting(ctx, tx, id, ref, current.ID, input.Action); err != nil {
		return err
	}
	payment, err := readSupportPayment(ctx, tx, order, row.Order, row.Payment)
	if err != nil {
		return err
	}
	if payment != local {
		return ErrBuyerSupportUnverified
	}
	if input.Action == "recommend" {
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET state='second_review',first_reviewer=$2,
		  order_id=$3,payment_id=$4,evidence_ref=$5,relation=$6,updated_at=now() WHERE id=$1`,
			id, current.ID, payment.OrderID, payment.PaymentID, ref, input.Relation); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO billing.buyer_support_tickets(case_id,ticket_id,qr_source_sha256)
		  SELECT $1,t.id,public.digest(t.qr_code_data,'sha256') FROM billing.guest_recoverable_tickets t WHERE t.order_id=$2 AND t.public_uuid=ANY($3)
		  AND t.status='sold' AND t.checked_in_at IS NULL AND t.qr_code_data IS NOT NULL
		  AND NOT EXISTS(SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=t.id)`, id, payment.OrderID, selected)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != int64(len(selected)) {
			return ErrBuyerSupportUnverified
		}
		if err = auditSupportEvidence(ctx, tx, id, current.ID, "recommended", "independent_evidence", input.EvidenceCategories); err != nil {
			return err
		}
	} else {
		var permitted bool
		if err = tx.QueryRow(ctx, `SELECT evidence_ref IS NOT NULL AND receipt_expires_at>now()
		  FROM billing.buyer_support_cases WHERE id=$1`, id).Scan(&permitted); err != nil {
			return err
		}
		if !permitted {
			return ErrBuyerSupportUnverified
		}
		if err = assertSupportTicketScope(ctx, tx, id, payment.OrderID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE billing.buyer_support_cases SET state='approved',second_reviewer=$2,
		  approved_until=least(receipt_expires_at,now()+interval '48 hours'),updated_at=now() WHERE id=$1`, id, current.ID); err != nil {
			return err
		}
		if err = auditSupportEvidence(ctx, tx, id, current.ID, "approved", "confirmed", input.EvidenceCategories); err != nil {
			return err
		}
	}
	if err = removeSupportLinks(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func reviewPermitted(ctx context.Context, tx pgx.Tx, row supportReviewRow, actor supportActor, action string) error {
	if !actor.Approve {
		return ErrBuyerSupportDenied
	}
	if action == "recommend" {
		if row.Owner == nil || *row.Owner != actor.ID || (row.State != "in_review" && row.State != "needs_verification") {
			return ErrBuyerSupportDenied
		}
		return nil
	}
	if row.State != "second_review" || row.First == nil || row.Order == nil || row.Payment == nil || *row.First == actor.ID {
		return ErrBuyerSupportDenied
	}
	active, err := supportReviewerActive(ctx, tx, *row.First)
	if err != nil {
		return err
	}
	if !active {
		return ErrBuyerSupportDenied
	}
	return nil
}

func assertSupportTicketScope(ctx context.Context, tx pgx.Tx, id uuid.UUID, order int64) error {
	var count, valid int
	err := tx.QueryRow(ctx, `SELECT count(*),count(t.id) FROM billing.buyer_support_tickets b
	  LEFT JOIN billing.guest_recoverable_tickets t ON t.id=b.ticket_id AND t.order_id=$2
	    AND t.status='sold' AND t.checked_in_at IS NULL AND t.qr_code_data IS NOT NULL
	    AND b.qr_source_sha256=public.digest(t.qr_code_data,'sha256')
	    AND NOT EXISTS(SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=t.id)
	  WHERE b.case_id=$1`, id, order).Scan(&count, &valid)
	if err != nil {
		return err
	}
	if count == 0 || valid != count {
		return ErrBuyerSupportUnverified
	}
	return nil
}

package services

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type BuyerSupportAudit struct {
	Actor, Action, Reason, OccurredAt, MeetingAt, AssignedTo string
	EvidenceCategories                                       []string
}

type BuyerSupportReview struct {
	Folio, State, Reason, OrderHint, PurchaseDay, OpenedAt, UpdatedAt                 string
	OrderID, PaymentState, DeliveryState, EarliestEvent, EvidenceRef, Relation, Owner string
	ReviewRef, MeetingStartsAt                                                        string
	AmountHintMinor                                                                   int64
	EventSoonReported, AssignedToMe, Escalated                                        bool
	TicketIDs, CandidateOrderIDs                                                      []string
	Audit                                                                             []BuyerSupportAudit
}

func (s *BuyerSupport) Queue(ctx context.Context, page int32, includeClosed bool) ([]BuyerSupportReview, int32, bool, error) {
	if page < 1 || page > 10000 {
		return nil, 0, false, ErrBuyerSupportInput
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	defer tx.Rollback(ctx)
	actor, err := currentSupportActor(ctx, tx)
	if err != nil {
		return nil, 0, false, err
	}
	items, err := readSupportQueue(ctx, tx, actor, page, includeClosed)
	if err != nil {
		return nil, 0, false, err
	}
	const pageSize = 20
	var next int32
	if len(items) > pageSize {
		items = items[:pageSize]
		next = page + 1
	}
	return items, next, actor.Approve, nil
}

func readSupportQueue(ctx context.Context, tx pgx.Tx, actor supportActor, page int32, includeClosed bool) ([]BuyerSupportReview, error) {
	rows, err := tx.Query(ctx, `SELECT c.id::text,c.state,c.reason,COALESCE(c.order_hint::text,''),
	  COALESCE(c.purchase_day::text,''),COALESCE(c.amount_hint_minor,0),c.event_soon_reported,
	  c.opened_at::text,c.updated_at::text,COALESCE(c.owner_id=$1,false),
	  COALESCE(o.public_uuid::text,''),COALESCE(o.payment_status,''),COALESCE(mail.status,''),
	  COALESCE(event.starts_at::text,''),COALESCE(c.evidence_ref::text,''),COALESCE(c.relation,''),
	  COALESCE(owner.public_uuid::text,''),c.escalated_at IS NOT NULL,
	  COALESCE(m.id::text,''),COALESCE(to_char(m.starts_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
	  ARRAY(SELECT candidate.public_uuid::text FROM billing.orders candidate
	    WHERE c.owner_id=$1 AND $4 AND c.order_hint IS NULL AND o.id IS NULL
	      AND c.purchase_day IS NOT NULL AND c.amount_hint_minor IS NOT NULL
	      AND candidate.created_at>=(c.purchase_day::timestamp AT TIME ZONE 'America/Mexico_City')
	      AND candidate.created_at<((c.purchase_day+1)::timestamp AT TIME ZONE 'America/Mexico_City')
	      AND candidate.total_amount=c.amount_hint_minor::numeric/100
	    ORDER BY candidate.id LIMIT 5),
	  ARRAY(SELECT t.public_uuid::text FROM billing.buyer_support_tickets b JOIN ticketing.tickets t ON t.id=b.ticket_id
	    WHERE b.case_id=c.id ORDER BY t.public_uuid)
	  FROM billing.buyer_support_cases c LEFT JOIN billing.orders o ON o.id=c.order_id
	  LEFT JOIN billing.buyer_support_meetings m ON m.case_id=c.id AND m.reviewer_id=$1 AND (
	    (m.stage=1 AND c.state IN ('in_review','needs_verification')) OR (m.stage=2 AND c.state='second_review'))
	  LEFT JOIN auth.users owner ON owner.id=c.owner_id
	  LEFT JOIN LATERAL (SELECT j.status::text FROM notifications.ticket_email_jobs j WHERE j.order_id=o.id
	    ORDER BY j.created_at DESC LIMIT 1) mail ON true
	  LEFT JOIN LATERAL (SELECT min(e.starts_at) starts_at FROM ticketing.tickets t
	    JOIN ticketing.events e ON e.id=t.event_id WHERE t.order_id=o.id AND e.starts_at>=now()) event ON true
	  WHERE $2 OR c.state NOT IN ('access_issued','unverified','revoked')
	  ORDER BY (c.escalated_at IS NOT NULL) DESC,(event.starts_at BETWEEN now() AND now()+interval '24 hours') DESC NULLS LAST,
	    c.event_soon_reported DESC,c.opened_at,c.id OFFSET $3 LIMIT 21`, actor.ID, includeClosed, (page-1)*20, actor.Approve)
	if err != nil {
		return nil, err
	}
	var items []BuyerSupportReview
	for rows.Next() {
		var item BuyerSupportReview
		if err = rows.Scan(&item.Folio, &item.State, &item.Reason, &item.OrderHint, &item.PurchaseDay, &item.AmountHintMinor,
			&item.EventSoonReported, &item.OpenedAt, &item.UpdatedAt, &item.AssignedToMe, &item.OrderID,
			&item.PaymentState, &item.DeliveryState, &item.EarliestEvent, &item.EvidenceRef, &item.Relation, &item.Owner,
			&item.Escalated, &item.ReviewRef, &item.MeetingStartsAt, &item.CandidateOrderIDs, &item.TicketIDs); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for index := range items {
		audits, err := tx.Query(ctx, `SELECT COALESCE(u.public_uuid::text,''),a.action,a.reason,a.occurred_at::text,
		  COALESCE(a.meeting_at::text,''),a.evidence_categories,COALESCE(assignee.public_uuid::text,'')
		  FROM billing.buyer_support_audit a LEFT JOIN auth.users u ON u.id=a.actor_id
		  LEFT JOIN auth.users assignee ON assignee.id=a.assigned_to
		  WHERE a.case_id=$1 ORDER BY a.id DESC LIMIT 25`, items[index].Folio)
		if err != nil {
			return nil, err
		}
		for audits.Next() {
			var a BuyerSupportAudit
			if err = audits.Scan(&a.Actor, &a.Action, &a.Reason, &a.OccurredAt, &a.MeetingAt, &a.EvidenceCategories, &a.AssignedTo); err != nil {
				audits.Close()
				return nil, err
			}
			items[index].Audit = append(items[index].Audit, a)
		}
		audits.Close()
		if err = audits.Err(); err != nil {
			return nil, err
		}
	}
	return items, nil
}

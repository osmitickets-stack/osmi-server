package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/stripe/stripe-go/v83"
)

var (
	ErrBuyerSupportDenied     = errors.New("support operation unavailable")
	ErrBuyerSupportInput      = errors.New("invalid support request")
	ErrBuyerSupportUnverified = errors.New("payment or review could not be verified")
)

type BuyerSupport struct {
	db            *pgxpool.Pool
	readPayment   func(context.Context, string) (*stripe.PaymentIntent, error)
	meetingOrigin string
}

func NewBuyerSupport(db *pgxpool.Pool, readPayment func(context.Context, string) (*stripe.PaymentIntent, error)) *BuyerSupport {
	return &BuyerSupport{db: db, readPayment: readPayment}
}

func (s *BuyerSupport) SetMeetingOrigin(origin string) { s.meetingOrigin = origin }

type BuyerSupportCase struct {
	Folio, State, Outcome, Receipt             string
	MeetingStartsAt, MeetingEndsAt, MeetingURL string
	ContactUnavailable                         bool
	ExpiresInSeconds                           int32
}

func (s *BuyerSupport) Start(ctx context.Context, reason, orderHint, purchaseDay string, amount int64, eventSoon bool) (BuyerSupportCase, error) {
	// Intake is independent of whether any of the supplied purchase clues
	// match. No unstructured text or attachments cross this boundary.
	if (reason != "wrong_email" && reason != "mailbox_lost" && reason != "not_received") ||
		amount < 0 || amount > 999999999999999 {
		return BuyerSupportCase{}, ErrBuyerSupportInput
	}
	var order *uuid.UUID
	if orderHint != "" {
		id, err := uuid.Parse(orderHint)
		if err != nil || id == uuid.Nil || id.String() != orderHint {
			return BuyerSupportCase{}, ErrBuyerSupportInput
		}
		order = &id
	}
	var day *time.Time
	if purchaseDay != "" {
		value, err := time.Parse(time.DateOnly, purchaseDay)
		if err != nil || value.Year() < 2000 || value.After(time.Now().UTC().Add(24*time.Hour)) {
			return BuyerSupportCase{}, ErrBuyerSupportInput
		}
		day = &value
	}
	receipt, err := randomGuestAccessToken()
	if err != nil {
		return BuyerSupportCase{}, err
	}
	digest := sha256.Sum256([]byte(receipt))
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return BuyerSupportCase{}, err
	}
	defer tx.Rollback(ctx)
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO billing.buyer_support_cases
	  (receipt_hash,reason,order_hint,purchase_day,amount_hint_minor,event_soon_reported)
	  VALUES ($1,$2,$3,$4,NULLIF($5::bigint,0),$6) RETURNING id`,
		digest[:], reason, order, day, amount, eventSoon).Scan(&id)
	if err != nil {
		return BuyerSupportCase{}, err
	}
	if err = supportAudit(ctx, tx, id, nil, "received", "intake"); err != nil {
		return BuyerSupportCase{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return BuyerSupportCase{}, err
	}
	return BuyerSupportCase{Folio: id.String(), State: "received", Receipt: receipt, ExpiresInSeconds: 14 * 24 * 60 * 60}, nil
}

func (s *BuyerSupport) Read(ctx context.Context, receipt string) (BuyerSupportCase, error) {
	if len(receipt) != 43 {
		return BuyerSupportCase{}, ErrBuyerSupportDenied
	}
	digest := sha256.Sum256([]byte(receipt))
	var result BuyerSupportCase
	err := s.db.QueryRow(ctx, `SELECT c.id::text,
	  CASE WHEN c.state='second_review' THEN 'in_review'
	       WHEN c.state='approved' AND c.approved_until<=now() THEN 'needs_verification' ELSE c.state END,
	  COALESCE(c.outcome,''),COALESCE(ch.delivery_status IN ('unavailable','bounced','complained','rejected'),false),
	  ceil(extract(epoch FROM c.receipt_expires_at-now()))::integer,
	  COALESCE(to_char(m.starts_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
	  COALESCE(to_char(m.ends_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
	  CASE WHEN now()>=m.starts_at-interval '10 minutes' AND now()<m.ends_at THEN COALESCE(m.join_url,'') ELSE '' END
	  FROM billing.buyer_support_cases c
	  LEFT JOIN billing.buyer_support_contact v ON v.case_id=c.id
	  LEFT JOIN billing.guest_purchase_challenges ch ON ch.mailbox_key=v.challenge_key
	  LEFT JOIN billing.buyer_support_meetings m ON m.case_id=c.id AND now()<m.ends_at AND m.join_url IS NOT NULL
	  AND EXISTS (SELECT 1 FROM auth.users reviewer JOIN auth.buyer_support_staff a ON a.user_id=reviewer.id
	    WHERE reviewer.id=m.reviewer_id AND reviewer.is_active AND reviewer.is_superuser AND a.active AND a.can_approve) AND (
	    (m.stage=1 AND c.state IN ('in_review','needs_verification')) OR (m.stage=2 AND c.state='second_review'))
	  WHERE c.receipt_hash=$1 AND c.receipt_expires_at>now()`, digest[:]).
		Scan(&result.Folio, &result.State, &result.Outcome, &result.ContactUnavailable, &result.ExpiresInSeconds,
			&result.MeetingStartsAt, &result.MeetingEndsAt, &result.MeetingURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return BuyerSupportCase{}, ErrBuyerSupportDenied
	}
	if result.MeetingURL != "" && !institutionalMeeting(s.meetingOrigin, result.MeetingURL) {
		result.MeetingURL = ""
	}
	return result, err
}

type BuyerSupportDecision struct {
	Folio, Action, OrderID, EvidenceRef, Relation, Outcome string
	MeetingStartsAt, MeetingURL, AssigneeID                string
	TicketIDs, EvidenceCategories                          []string
}

type supportActor struct {
	ID      int64
	Approve bool
}

func currentSupportActor(ctx context.Context, tx pgx.Tx) (supportActor, error) {
	public, ok := osmicontext.GetUserID(ctx)
	if !ok {
		return supportActor{}, ErrBuyerSupportDenied
	}
	var actor supportActor
	err := tx.QueryRow(ctx, `SELECT u.id,m.can_approve AND u.is_superuser
	  FROM auth.users u JOIN auth.buyer_support_staff m ON u.id=m.user_id
	  WHERE u.public_uuid=$1 AND u.is_active AND m.active FOR SHARE OF u,m`, public).
		Scan(&actor.ID, &actor.Approve)
	if errors.Is(err, pgx.ErrNoRows) {
		return supportActor{}, ErrBuyerSupportDenied
	}
	return actor, err
}

func supportMemberActive(ctx context.Context, tx pgx.Tx, owner int64) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, `SELECT u.is_active AND m.active FROM auth.buyer_support_staff m
	  JOIN auth.users u ON u.id=m.user_id WHERE u.id=$1 FOR SHARE OF u,m`, owner).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return active, err
}

func supportReviewerActive(ctx context.Context, tx pgx.Tx, owner int64) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, `SELECT u.is_active AND u.is_superuser AND m.active AND m.can_approve
	  FROM auth.buyer_support_staff m JOIN auth.users u ON u.id=m.user_id
	  WHERE u.id=$1 FOR SHARE OF u,m`, owner).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return active, err
}

func supportAudit(ctx context.Context, tx pgx.Tx, id uuid.UUID, actor any, action, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.buyer_support_audit(case_id,actor_id,action,reason) VALUES($1,$2,$3,$4)`, id, actor, action, reason)
	return err
}

type supportReviewRow struct {
	State, Relation                      string
	Owner, First, Second, Order, Payment *int64
}

func lockSupportReview(ctx context.Context, tx pgx.Tx, id uuid.UUID) (supportReviewRow, error) {
	var row supportReviewRow
	err := tx.QueryRow(ctx, `SELECT state,COALESCE(relation,''),owner_id,first_reviewer,second_reviewer,order_id,payment_id
	  FROM billing.buyer_support_cases WHERE id=$1 FOR UPDATE`, id).
		Scan(&row.State, &row.Relation, &row.Owner, &row.First, &row.Second, &row.Order, &row.Payment)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrBuyerSupportDenied
	}
	return row, err
}

type supportPayment struct {
	OrderID, PaymentID, Minor, RefundedMinor int64
	PublicOrder, Intent, Currency            string
}

func readSupportPayment(ctx context.Context, tx pgx.Tx, public string, order, payment *int64) (supportPayment, error) {
	var result supportPayment
	rows, err := tx.Query(ctx, `SELECT o.id,p.id,(p.amount*100)::bigint,o.public_uuid::text,
	  p.provider_transaction_id,p.currency::text,
	  (SELECT COALESCE(round(sum(r.refund_amount)*100),0)::bigint FROM billing.refunds r
	    WHERE r.payment_id=p.id AND r.status='succeeded' AND r.reconciliation_status='reconciled')
	  FROM billing.guest_recoverable_orders g JOIN billing.orders o ON o.id=g.id
	  JOIN billing.payments p ON p.order_id=o.id
	  JOIN billing.payment_providers v ON v.id=p.provider_id AND v.code='stripe'
	  WHERE ($1::uuid IS NULL OR o.public_uuid=$1) AND ($2::bigint IS NULL OR o.id=$2)
	    AND p.status='completed' AND p.processed_at IS NOT NULL
	    AND p.provider_transaction_id IS NOT NULL AND p.amount=o.total_amount AND p.currency=o.currency
	    AND g.payment_status IN ('paid','partially_refunded')
	    AND NOT EXISTS (SELECT 1 FROM billing.refunds r WHERE r.payment_id=p.id
	      AND r.reconciliation_status='review_required')
	  ORDER BY p.id LIMIT 2 FOR SHARE OF o,p`, optionalSupportUUID(public), order)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	if !rows.Next() {
		return result, ErrBuyerSupportUnverified
	}
	err = rows.Scan(&result.OrderID, &result.PaymentID, &result.Minor, &result.PublicOrder, &result.Intent, &result.Currency, &result.RefundedMinor)
	if err != nil {
		return result, err
	}
	if rows.Next() || (payment != nil && result.PaymentID != *payment) {
		return result, ErrBuyerSupportUnverified
	}
	return result, rows.Err()
}

func optionalSupportUUID(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *BuyerSupport) confirmProvider(ctx context.Context, local supportPayment) error {
	if s.readPayment == nil {
		return ErrBuyerSupportUnverified
	}
	remote, err := s.readPayment(ctx, local.Intent)
	if err != nil || remote == nil || remote.ID != local.Intent || string(remote.Status) != "succeeded" ||
		remote.AmountReceived != local.Minor || !strings.EqualFold(string(remote.Currency), local.Currency) ||
		remote.Metadata["order_id"] != local.PublicOrder || remote.LatestCharge == nil ||
		!remote.LatestCharge.Paid || remote.LatestCharge.Disputed || remote.LatestCharge.Refunded ||
		remote.LatestCharge.AmountRefunded != local.RefundedMinor {
		return ErrBuyerSupportUnverified
	}
	return nil
}

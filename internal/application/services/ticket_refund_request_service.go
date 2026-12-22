package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

var ErrTicketRefundUnavailable = errors.New("ticket refund request is unavailable")

// TicketRefundRequestService accepts a ticket-level request. It never invokes
// Stripe or blocks a credential; those are separate authorized transitions.
type TicketRefundRequestService struct {
	tickets         repository.TicketRepository
	access          *BuyerAuthorizationService
	provider        TicketRefundProvider
	reconciler      TicketRefundReconciler
	challengeSender RefundGuestChallengeSender
}

// TicketRefundProvider is injected so isolated tests cannot call Stripe.
// A production adapter must use the persisted key and return the provider's
// actual refund identity and status, never a locally invented success.
type TicketRefundProvider interface {
	CreateRefund(ctx context.Context, paymentIntent string, amountMinor int64, idempotencyKey, requestFolio string) (repository.StripeRefund, error)
}

type TicketRefundReconciler interface {
	ReconcileStripeRefund(ctx context.Context, refund repository.StripeRefund) error
}

func (s *TicketRefundRequestService) SetExecutionProvider(provider TicketRefundProvider, reconciler TicketRefundReconciler) {
	s.provider, s.reconciler = provider, reconciler
}

// ExecuteProviderRefund persists the hold and provider key before the external
// call. Unknown outcomes keep the hold; retrying uses the same key only while
// it remains within the provider's idempotency retention window. Older cases
// require manual reconciliation of the actual provider state.
func (s *TicketRefundRequestService) ExecuteProviderRefund(ctx context.Context, folio string) error {
	if s == nil || s.provider == nil || s.reconciler == nil {
		return ErrTicketRefundUnavailable
	}
	key, paymentIntent, amount, err := s.BeginProcessing(ctx, folio)
	if err != nil {
		return err
	}
	requestUUID, _ := uuid.Parse(folio)
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	var started time.Time
	if err := tx.QueryRow(ctx, `SELECT processing_at FROM billing.refund_requests WHERE public_uuid=$1 AND status='processing'`, requestUUID).Scan(&started); err != nil {
		tx.Rollback(ctx)
		return ErrTicketRefundUnavailable
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if time.Since(started) >= 23*time.Hour {
		return s.holdRefundForReview(ctx, requestUUID)
	}
	result, err := s.provider.CreateRefund(ctx, paymentIntent, amount, key, folio)
	if err != nil {
		// A timeout may occur after Stripe accepted the refund. Never release the
		// selected QR or issue a new idempotency key from this error alone.
		return s.holdRefundForReview(ctx, requestUUID)
	}
	if result.PaymentIntentID != paymentIntent || result.RequestPublicID != folio ||
		result.AmountMinor != amount || !strings.EqualFold(result.Currency, "MXN") || !strings.HasPrefix(result.ID, "re_") {
		return s.holdRefundForReview(ctx, requestUUID)
	}
	return s.reconciler.ReconcileStripeRefund(ctx, result)
}

// The approver is responsible for investigating an uncertain provider result.
// This persistent case never changes the financial ledger or ticket hold.
func (s *TicketRefundRequestService) holdRefundForReview(ctx context.Context, requestUUID uuid.UUID) error {
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return ErrTicketRefundUnavailable
	}
	tag, err := tx.Exec(ctx, `INSERT INTO billing.refund_review_cases(request_id,owner_user_id)
		SELECT id,coalesce(approved_by,$2) FROM billing.refund_requests
		WHERE public_uuid=$1 AND status IN ('processing','review_required')
		ON CONFLICT(request_id) DO NOTHING`, requestUUID, actorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing.refund_review_cases c
			JOIN billing.refund_requests r ON r.id=c.request_id
			WHERE r.public_uuid=$1 AND c.status='open')`, requestUUID).Scan(&exists); err != nil || !exists {
			return ErrTicketRefundUnavailable
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return repository.ErrRefundReviewRequired
}

// TicketRefundView contains public identifiers and amounts already fixed in
// PostgreSQL. It never exposes payment or internal ticket identifiers.
type TicketRefundView struct {
	Folio, OrderID, Reason, Status, Currency, RejectionReason string
	RequestedMinor, ApprovedMinor                             int64
	Tickets                                                   []TicketRefundViewItem
	History                                                   []RefundStatusEvent
	RequestedAt                                               time.Time
	ApprovedAt, CompletedAt                                   *time.Time
}

type RefundStatusEvent struct {
	Status    string
	ChangedAt time.Time
}

type TicketRefundViewItem struct {
	TicketID    string
	AmountMinor int64
}

type RefundEligibleTicket struct {
	TicketID, OrderID, EventName, EventStatus, Currency string
	EventEndsAt                                         time.Time
	PaidMinor                                           int64
	VoluntaryAvailable                                  bool
}

// RefundAdminQueue keeps ticket requests and unassigned provider refunds
// visible to active administrators. It contains no buyer contact or QR data.
type RefundAdminQueue struct {
	Requests                                                   []RefundAdminRequest
	Exceptions                                                 []RefundAdminException
	NextRequestPage, NextExceptionPage                         int
	OpenReviewCases, OverdueReviewCases, UnassignedReviewCases int64
}

type RefundAdminRequest struct {
	Folio, OrderID, Status, Currency string
	RequestedMinor                   int64
	TicketCount                      int32
	RequestedAt                      time.Time
	ProcessingAt                     *time.Time
	ReviewOwner                      string
	ReviewDueAt                      *time.Time
	ReviewOverdue                    bool
}

type RefundAdminException struct {
	ProviderRefundID, OrderID, ProviderStatus, Currency string
	AmountMinor                                         int64
	CreatedAt                                           time.Time
	ReviewOwner                                         string
	ReviewDueAt                                         *time.Time
	ReviewOverdue                                       bool
}

// ListAdminQueue gives operators a bounded view of cases that still require
// action. Financial exceptions with no verified ticket request are separate;
// the query never guesses their ticket from the refunded amount.
func (s *TicketRefundRequestService) ListAdminQueue(ctx context.Context, page, pageSize int) (*RefundAdminQueue, error) {
	if s == nil || s.tickets == nil || page < 1 || page > 10000 || pageSize < 1 || pageSize > 100 {
		return nil, ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := s.adminID(ctx, tx); err != nil {
		return nil, ErrTicketRefundUnavailable
	}
	result := &RefundAdminQueue{}
	if err := tx.QueryRow(ctx, `SELECT open_cases,overdue_cases,unassigned_cases FROM billing.refund_review_alert_counts`).
		Scan(&result.OpenReviewCases, &result.OverdueReviewCases, &result.UnassignedReviewCases); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT r.public_uuid::text,o.public_uuid::text,r.status,r.requested_minor,
		o.currency::text,r.requested_at,r.processing_at,
		(SELECT count(*) FROM billing.refund_request_tickets rt WHERE rt.request_id=r.id),
		CASE WHEN c.owner_user_id IS NULL THEN 'Equipo administrador' ELSE 'Administrador asignado' END,
		c.due_at,COALESCE(c.due_at<now(),false)
		FROM billing.refund_requests r JOIN billing.orders o ON o.id=r.order_id
		LEFT JOIN billing.refund_review_cases c ON c.request_id=r.id AND c.status='open'
		WHERE r.status IN ('requested','approved','processing','review_required')
		ORDER BY r.requested_at,r.id LIMIT $1 OFFSET $2`, pageSize+1, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item RefundAdminRequest
		var count int64
		if err := rows.Scan(&item.Folio, &item.OrderID, &item.Status, &item.RequestedMinor,
			&item.Currency, &item.RequestedAt, &item.ProcessingAt, &count,
			&item.ReviewOwner, &item.ReviewDueAt, &item.ReviewOverdue); err != nil {
			rows.Close()
			return nil, err
		}
		item.TicketCount = int32(count)
		result.Requests = append(result.Requests, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(result.Requests) > pageSize {
		result.Requests = result.Requests[:pageSize]
		result.NextRequestPage = page + 1
	}
	rows, err = tx.Query(ctx, `SELECT r.provider_refund_id,o.public_uuid::text,r.status,
		round(r.refund_amount*100)::bigint,r.currency::text,r.created_at,
		CASE WHEN c.owner_user_id IS NULL THEN 'Equipo administrador'
		WHEN NOT coalesce(u.is_active AND u.is_superuser,false) THEN 'Reasignación requerida'
		ELSE coalesce(nullif(u.full_name,''),'Administrador '||u.public_uuid::text) END,
		c.due_at,COALESCE(c.due_at<now(),false)
		FROM billing.refunds r JOIN billing.orders o ON o.id=r.order_id
		LEFT JOIN billing.refund_review_cases c ON c.refund_id=r.id AND c.status='open'
		LEFT JOIN auth.users u ON u.id=c.owner_user_id
		WHERE r.reconciliation_status='review_required' AND r.request_id IS NULL
		AND r.provider_refund_id IS NOT NULL
		ORDER BY r.created_at,r.id LIMIT $1 OFFSET $2`, pageSize+1, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item RefundAdminException
		if err := rows.Scan(&item.ProviderRefundID, &item.OrderID, &item.ProviderStatus,
			&item.AmountMinor, &item.Currency, &item.CreatedAt,
			&item.ReviewOwner, &item.ReviewDueAt, &item.ReviewOverdue); err != nil {
			rows.Close()
			return nil, err
		}
		result.Exceptions = append(result.Exceptions, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(result.Exceptions) > pageSize {
		result.Exceptions = result.Exceptions[:pageSize]
		result.NextExceptionPage = page + 1
	}
	return result, tx.Commit(ctx)
}

// ListEligible returns at most 100 private, already-paid ticket snapshots per
// page. An order UUID alone never authorizes a guest request; an account list
// is derived only from the active account identity.
func (s *TicketRefundRequestService) ListEligible(ctx context.Context, orderPublicID, guestProof string, page, pageSize int) ([]RefundEligibleTicket, int, error) {
	if s == nil || s.tickets == nil || s.access == nil || page < 1 || page > 10000 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrTicketRefundUnavailable
	}
	var predicate string
	var arg any
	if orderPublicID != "" {
		parsed, err := uuid.Parse(orderPublicID)
		if err != nil || parsed.String() != orderPublicID || s.access.RequireOrderAccess(ctx, orderPublicID, guestProof) != nil {
			return nil, 0, ErrTicketRefundUnavailable
		}
		predicate, arg = "o.public_uuid=$1", parsed
	} else {
		customerID, err := s.access.CurrentCustomerID(ctx)
		if err != nil {
			return nil, 0, ErrTicketRefundUnavailable
		}
		predicate, arg = "o.customer_id=$1", customerID
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback(ctx)
	query := `SELECT t.public_uuid::text,o.public_uuid::text,e.name,e.status::text,e.ends_at,
		o.currency::text,s.paid_minor,s.event_ends_at_at_sale
		FROM ticketing.tickets t JOIN billing.orders o ON o.id=t.order_id
		JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=o.id
		JOIN ticketing.events e ON e.id=t.event_id
		LEFT JOIN billing.refund_ticket_claims c ON c.ticket_id=t.id
		WHERE ` + predicate + ` AND o.status='completed' AND o.payment_status IN ('paid','partially_refunded')
		AND t.status='sold' AND t.transferred_at IS NULL AND c.ticket_id IS NULL
		AND s.paid_minor>0 AND s.policy_version='checkout-zero-fees-v1'
		AND EXISTS (SELECT 1 FROM billing.payments p WHERE p.order_id=o.id AND p.status IN ('completed','partially_refunded'))
		AND NOT EXISTS (SELECT 1 FROM billing.refunds r JOIN billing.payments p ON p.id=r.payment_id
			WHERE p.order_id=o.id AND r.reconciliation_status='review_required')
		ORDER BY t.id DESC LIMIT $2 OFFSET $3`
	rows, err := tx.Query(ctx, query, arg, pageSize+1, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	var result []RefundEligibleTicket
	for rows.Next() {
		var item RefundEligibleTicket
		var saleEnd *time.Time
		if err := rows.Scan(&item.TicketID, &item.OrderID, &item.EventName, &item.EventStatus,
			&item.EventEndsAt, &item.Currency, &item.PaidMinor, &saleEnd); err != nil {
			rows.Close()
			return nil, 0, err
		}
		item.VoluntaryAvailable = saleEnd != nil && time.Now().Before(*saleEnd) &&
			time.Now().Before(item.EventEndsAt) &&
			(item.EventStatus == "published" || item.EventStatus == "sold_out" || item.EventStatus == "live")
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	nextPage := 0
	if len(result) > pageSize {
		result = result[:pageSize]
		nextPage = page + 1
	}
	return result, nextPage, tx.Commit(ctx)
}

// Get lets a buyer inspect a refund only after proving access to its order.
// The same generic error is used for an unknown folio and denied access.
func (s *TicketRefundRequestService) Get(ctx context.Context, folio, guestProof string) (*TicketRefundView, error) {
	return s.GetWithGuestToken(ctx, folio, guestProof, "")
}

func (s *TicketRefundRequestService) GetWithGuestToken(ctx context.Context, folio, guestProof, guestToken string) (*TicketRefundView, error) {
	if s == nil || s.tickets == nil || s.access == nil {
		return nil, ErrTicketRefundUnavailable
	}
	requestUUID, err := uuid.Parse(folio)
	if err != nil || requestUUID.String() != folio {
		return nil, ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var orderPublicID string
	if err := tx.QueryRow(ctx, `SELECT o.public_uuid::text FROM billing.refund_requests r
		JOIN billing.orders o ON o.id=r.order_id WHERE r.public_uuid=$1`, requestUUID).Scan(&orderPublicID); err != nil {
		return nil, ErrTicketRefundUnavailable
	}
	if err := s.access.RequireOrderAccess(ctx, orderPublicID, guestProof); err != nil {
		if guestToken == "" || s.requireGuestAccessTokenTx(ctx, tx, requestUUID, guestToken) != nil {
			return nil, ErrTicketRefundUnavailable
		}
	}
	view, err := loadTicketRefundView(ctx, tx, requestUUID)
	if err != nil {
		return nil, err
	}
	return view, tx.Commit(ctx)
}

// GetForAdmin is reserved for active superusers managing the refund queue.
func (s *TicketRefundRequestService) GetForAdmin(ctx context.Context, folio string) (*TicketRefundView, error) {
	requestUUID, err := uuid.Parse(folio)
	if s == nil || s.tickets == nil || err != nil || requestUUID.String() != folio {
		return nil, ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := s.adminID(ctx, tx); err != nil {
		return nil, ErrTicketRefundUnavailable
	}
	view, err := loadTicketRefundView(ctx, tx, requestUUID)
	if err != nil {
		return nil, err
	}
	return view, tx.Commit(ctx)
}

func loadTicketRefundView(ctx context.Context, tx pgx.Tx, requestUUID uuid.UUID) (*TicketRefundView, error) {
	var view TicketRefundView
	var approved *int64
	if err := tx.QueryRow(ctx, `SELECT r.public_uuid::text,o.public_uuid::text,r.reason_code,r.status,
		r.requested_minor,r.approved_minor,o.currency::text,coalesce(r.rejection_reason,''),
		r.requested_at,r.approved_at,r.completed_at FROM billing.refund_requests r
		JOIN billing.orders o ON o.id=r.order_id WHERE r.public_uuid=$1`, requestUUID).Scan(
		&view.Folio, &view.OrderID, &view.Reason, &view.Status, &view.RequestedMinor, &approved,
		&view.Currency, &view.RejectionReason, &view.RequestedAt, &view.ApprovedAt, &view.CompletedAt); err != nil {
		return nil, ErrTicketRefundUnavailable
	}
	if approved != nil {
		view.ApprovedMinor = *approved
	}
	rows, err := tx.Query(ctx, `SELECT t.public_uuid::text,rt.amount_minor
		FROM billing.refund_requests r JOIN billing.refund_request_tickets rt ON rt.request_id=r.id
		JOIN ticketing.tickets t ON t.id=rt.ticket_id WHERE r.public_uuid=$1 ORDER BY t.public_uuid`, requestUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item TicketRefundViewItem
		if err := rows.Scan(&item.TicketID, &item.AmountMinor); err != nil {
			return nil, err
		}
		view.Tickets = append(view.Tickets, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(view.Tickets) == 0 {
		return nil, ErrTicketRefundUnavailable
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT to_status,created_at FROM (
		SELECT id,to_status,created_at FROM billing.refund_request_audit
		WHERE request_id=(SELECT id FROM billing.refund_requests WHERE public_uuid=$1)
		ORDER BY id DESC LIMIT 100
	) recent ORDER BY id`, requestUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item RefundStatusEvent
		if err := rows.Scan(&item.Status, &item.ChangedAt); err != nil {
			return nil, err
		}
		view.History = append(view.History, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &view, nil
}

func NewTicketRefundRequestService(tickets repository.TicketRepository, access *BuyerAuthorizationService) *TicketRefundRequestService {
	return &TicketRefundRequestService{tickets: tickets, access: access}
}

func (s *TicketRefundRequestService) Submit(ctx context.Context, orderPublicID, guestProof string, ticketPublicIDs []string, reason string) (string, int64, error) {
	allowedReasons := map[string]bool{
		"voluntary": true, "event_cancelled": true, "event_changed": true,
		"platform_error": true, "duplicate_charge": true, "payment_error": true,
		"fraud": true, "chargeback": true, "other": true,
	}
	if s == nil || s.tickets == nil || s.access == nil || !allowedReasons[reason] || len(ticketPublicIDs) == 0 || len(ticketPublicIDs) > 20 {
		return "", 0, ErrTicketRefundUnavailable
	}
	orderUUID, err := uuid.Parse(orderPublicID)
	if err != nil || orderUUID.String() != orderPublicID {
		return "", 0, ErrTicketRefundUnavailable
	}
	ids := make([]string, len(ticketPublicIDs))
	seen := make(map[string]bool, len(ticketPublicIDs))
	for i, id := range ticketPublicIDs {
		parsed, parseErr := uuid.Parse(id)
		if parseErr != nil || parsed.String() != id || seen[id] {
			return "", 0, ErrTicketRefundUnavailable
		}
		seen[id] = true
		ids[i] = id
	}
	sort.Strings(ids)
	if err := s.access.RequireOrderAccess(ctx, orderPublicID, guestProof); err != nil {
		return "", 0, ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return "", 0, fmt.Errorf("begin refund request: %w", err)
	}
	defer tx.Rollback(ctx)

	// Use the same lock order as refund reconciliation: payment, order, ticket.
	var orderID int64
	if err := tx.QueryRow(ctx, "SELECT id FROM billing.orders WHERE public_uuid=$1", orderUUID).Scan(&orderID); err != nil {
		return "", 0, ErrTicketRefundUnavailable
	}
	var paymentID, paidMinor int64
	var paymentCount int
	rows, err := tx.Query(ctx, `SELECT id,round(amount*100)::bigint FROM billing.payments
		WHERE order_id=$1 AND status IN ('completed','partially_refunded') ORDER BY id FOR UPDATE`, orderID)
	if err != nil {
		return "", 0, err
	}
	for rows.Next() {
		paymentCount++
		if err = rows.Scan(&paymentID, &paidMinor); err != nil {
			break
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return "", 0, err
	}
	if paymentCount != 1 || paidMinor <= 0 {
		return "", 0, ErrTicketRefundUnavailable
	}
	var accountCustomerID *int64
	var orderStatus, paymentStatus, currency string
	var metadata map[string]any
	if err := tx.QueryRow(ctx, `SELECT customer_id,status::text,payment_status,currency::text,metadata
		FROM billing.orders WHERE id=$1 FOR UPDATE`, orderID).
		Scan(&accountCustomerID, &orderStatus, &paymentStatus, &currency, &metadata); err != nil {
		return "", 0, err
	}
	if orderStatus != "completed" || (paymentStatus != "paid" && paymentStatus != "partially_refunded") || currency != "MXN" {
		return "", 0, ErrTicketRefundUnavailable
	}
	var requesterUserID *int64
	if accountCustomerID != nil {
		customerID, accessErr := s.access.CurrentCustomerID(ctx)
		if accessErr != nil || customerID != *accountCustomerID {
			return "", 0, ErrTicketRefundUnavailable
		}
		if userPublicID, ok := osmicontext.GetUserID(ctx); ok {
			var id int64
			if err := tx.QueryRow(ctx, "SELECT id FROM auth.users WHERE public_uuid=$1 AND is_active", userPublicID).Scan(&id); err != nil {
				return "", 0, ErrTicketRefundUnavailable
			}
			requesterUserID = &id
		}
	} else {
		stored, _ := metadata["checkout_proof_sha256"].(string)
		expiresText, _ := metadata["checkout_proof_expires_at"].(string)
		expiresAt, parseErr := time.Parse(time.RFC3339, expiresText)
		expected, decodeErr := hex.DecodeString(stored)
		actual := sha256.Sum256([]byte(guestProof))
		if len(guestProof) != 43 || parseErr != nil || !time.Now().Before(expiresAt) || decodeErr != nil ||
			len(expected) != sha256.Size || subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
			return "", 0, ErrTicketRefundUnavailable
		}
	}
	var openExceptionCount int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM billing.refunds WHERE payment_id=$1 AND reconciliation_status='review_required'", paymentID).Scan(&openExceptionCount); err != nil {
		return "", 0, err
	}
	if openExceptionCount != 0 {
		return "", 0, ErrTicketRefundUnavailable
	}
	type selected struct{ id, amount int64 }
	selectedTickets := make([]selected, 0, len(ids))
	var totalMinor int64
	for _, id := range ids {
		var ticketID, amount int64
		var ticketOwner *int64
		var ticketStatus, policy, eventStatus string
		var transferred bool
		var currentEnd time.Time
		var saleEnd *time.Time
		err := tx.QueryRow(ctx, `SELECT t.id,t.customer_id,t.status::text,t.transferred_at IS NOT NULL,
			s.paid_minor,s.policy_version,e.status::text,e.ends_at,s.event_ends_at_at_sale FROM ticketing.tickets t
			JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=t.order_id
			JOIN ticketing.events e ON e.id=t.event_id
			WHERE t.public_uuid=$1 AND t.order_id=$2 FOR UPDATE OF t FOR SHARE OF e`, id, orderID).
			Scan(&ticketID, &ticketOwner, &ticketStatus, &transferred, &amount, &policy,
				&eventStatus, &currentEnd, &saleEnd)
		if err != nil || ticketStatus != "sold" || transferred || amount <= 0 || policy != "checkout-zero-fees-v1" ||
			(ticketOwner == nil) != (accountCustomerID == nil) ||
			(ticketOwner != nil && accountCustomerID != nil && *ticketOwner != *accountCustomerID) {
			return "", 0, ErrTicketRefundUnavailable
		}
		if reason == "voluntary" && (saleEnd == nil || !time.Now().Before(*saleEnd) ||
			!time.Now().Before(currentEnd) ||
			(eventStatus != "published" && eventStatus != "sold_out" && eventStatus != "live")) {
			return "", 0, ErrTicketRefundUnavailable
		}
		selectedTickets = append(selectedTickets, selected{ticketID, amount})
		totalMinor += amount
	}
	var alreadyRefunded int64
	if err := tx.QueryRow(ctx, "SELECT coalesce(round(sum(refund_amount)*100)::bigint,0) FROM billing.refunds WHERE payment_id=$1 AND status='succeeded'", paymentID).Scan(&alreadyRefunded); err != nil {
		return "", 0, err
	}
	if totalMinor <= 0 || totalMinor > paidMinor-alreadyRefunded {
		return "", 0, ErrTicketRefundUnavailable
	}
	var requestID int64
	var requestPublicID string
	err = tx.QueryRow(ctx, `INSERT INTO billing.refund_requests
		(order_id,payment_id,requested_by,reason_code,status,requested_minor,policy_version)
		VALUES ($1,$2,$3,$4,'requested',$5,'checkout-zero-fees-v1') RETURNING id,public_uuid::text`,
		orderID, paymentID, requesterUserID, reason, totalMinor).Scan(&requestID, &requestPublicID)
	if err != nil {
		return "", 0, err
	}
	for _, ticket := range selectedTickets {
		if _, err = tx.Exec(ctx, "INSERT INTO billing.refund_ticket_claims(ticket_id,request_id) VALUES ($1,$2)", ticket.id, requestID); err != nil {
			return "", 0, ErrTicketRefundUnavailable
		}
		if _, err = tx.Exec(ctx, "INSERT INTO billing.refund_request_tickets(request_id,ticket_id,amount_minor) VALUES ($1,$2,$3)", requestID, ticket.id, ticket.amount); err != nil {
			return "", 0, err
		}
	}
	if _, err = tx.Exec(ctx, "INSERT INTO billing.refund_request_audit(request_id,to_status,actor_user_id,note) VALUES ($1,'requested',$2,'Ticket-level request received')", requestID, requesterUserID); err != nil {
		return "", 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", 0, fmt.Errorf("commit ticket refund request: %w", err)
	}
	return strings.ToLower(requestPublicID), totalMinor, nil
}

func (s *TicketRefundRequestService) adminID(ctx context.Context, tx pgx.Tx) (int64, error) {
	if s == nil || s.access == nil || s.access.RequireSuperuser(ctx) != nil {
		return 0, ErrTicketRefundUnavailable
	}
	actorPublicID, ok := osmicontext.GetUserID(ctx)
	if !ok {
		return 0, ErrTicketRefundUnavailable
	}
	var actorID int64
	if err := tx.QueryRow(ctx, "SELECT id FROM auth.users WHERE public_uuid=$1 AND is_active AND is_superuser", actorPublicID).Scan(&actorID); err != nil {
		return 0, ErrTicketRefundUnavailable
	}
	return actorID, nil
}

// Approve freezes the exact ticket amount and records who accepted the
// economic responsibility. It does not call Stripe or change QR access.
func (s *TicketRefundRequestService) Approve(ctx context.Context, requestPublicID, responsibility string) error {
	if responsibility != "osmi" && responsibility != "organizer" && responsibility != "processor" && responsibility != "shared" {
		return ErrTicketRefundUnavailable
	}
	requestUUID, err := uuid.Parse(requestPublicID)
	if err != nil || requestUUID.String() != requestPublicID {
		return ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return err
	}
	var requestID, amount int64
	var status string
	if err := tx.QueryRow(ctx, `SELECT id,requested_minor,status FROM billing.refund_requests WHERE public_uuid=$1 FOR UPDATE`, requestUUID).
		Scan(&requestID, &amount, &status); err != nil || status != "requested" || amount <= 0 {
		return ErrTicketRefundUnavailable
	}
	if _, err := tx.Exec(ctx, `UPDATE billing.refund_requests SET status='approved',approved_minor=requested_minor,
		customer_refund_minor=requested_minor,economic_responsibility=$2,approved_by=$3,approved_at=now(),updated_at=now()
		WHERE id=$1 AND status='requested'`, requestID, responsibility, actorID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_request_audit(request_id,from_status,to_status,actor_user_id,note)
		VALUES ($1,'requested','approved',$2,'Exact selected-ticket amount approved')`, requestID, actorID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Reject closes an unprocessed request, releases only its claim and leaves
// the ticket credential untouched. A processing or settled request cannot be
// rejected through this transition.
func (s *TicketRefundRequestService) Reject(ctx context.Context, requestPublicID, explanation string) error {
	explanation = strings.TrimSpace(explanation)
	if len(explanation) < 5 || len(explanation) > 500 {
		return ErrTicketRefundUnavailable
	}
	requestUUID, err := uuid.Parse(requestPublicID)
	if err != nil || requestUUID.String() != requestPublicID {
		return ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return err
	}
	var requestID int64
	var oldStatus string
	if err := tx.QueryRow(ctx, `SELECT id,status FROM billing.refund_requests WHERE public_uuid=$1 FOR UPDATE`, requestUUID).
		Scan(&requestID, &oldStatus); err != nil || (oldStatus != "requested" && oldStatus != "approved") {
		return ErrTicketRefundUnavailable
	}
	var holds int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.refund_ticket_holds WHERE request_id=$1`, requestID).Scan(&holds); err != nil || holds != 0 {
		return ErrTicketRefundUnavailable
	}
	if _, err := tx.Exec(ctx, `UPDATE billing.refund_requests SET status='rejected',rejected_by=$2,
		rejection_reason=$3,completed_at=now(),updated_at=now() WHERE id=$1`, requestID, actorID, explanation); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM billing.refund_ticket_claims WHERE request_id=$1`, requestID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_request_audit(request_id,from_status,to_status,actor_user_id,note)
		VALUES ($1,$2,'rejected',$3,'Administrative rejection')`, requestID, oldStatus, actorID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// BeginProcessing persists a stable provider idempotency key and holds all
// selected tickets before any external refund call can be attempted.
func (s *TicketRefundRequestService) BeginProcessing(ctx context.Context, requestPublicID string) (string, string, int64, error) {
	requestUUID, err := uuid.Parse(requestPublicID)
	if err != nil || requestUUID.String() != requestPublicID {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	tx, err := s.tickets.BeginTx(ctx)
	if err != nil {
		return "", "", 0, err
	}
	defer tx.Rollback(ctx)
	actorID, err := s.adminID(ctx, tx)
	if err != nil {
		return "", "", 0, err
	}
	var requestID, orderID, paymentID, amount int64
	var reasonCode string
	if err := tx.QueryRow(ctx, `SELECT id,order_id,payment_id,reason_code FROM billing.refund_requests WHERE public_uuid=$1`, requestUUID).
		Scan(&requestID, &orderID, &paymentID, &reasonCode); err != nil {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	var paymentIntent, paymentStatus string
	var paidMinor int64
	if err := tx.QueryRow(ctx, `SELECT provider_transaction_id,status,round(amount*100)::bigint FROM billing.payments WHERE id=$1 FOR UPDATE`, paymentID).
		Scan(&paymentIntent, &paymentStatus, &paidMinor); err != nil {
		return "", "", 0, err
	}
	if !strings.HasPrefix(paymentIntent, "pi_") || (paymentStatus != "completed" && paymentStatus != "partially_refunded") {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	var orderStatus string
	if err := tx.QueryRow(ctx, `SELECT status::text FROM billing.orders WHERE id=$1 FOR UPDATE`, orderID).Scan(&orderStatus); err != nil || orderStatus != "completed" {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	var status, existingKey string
	if err := tx.QueryRow(ctx, `SELECT status,coalesce(provider_idempotency_key,''),coalesce(customer_refund_minor,0)
		FROM billing.refund_requests WHERE id=$1 FOR UPDATE`, requestID).Scan(&status, &existingKey, &amount); err != nil {
		return "", "", 0, err
	}
	if status == "processing" && existingKey != "" && amount > 0 {
		var selected, held int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM billing.refund_request_tickets WHERE request_id=$1),
			(SELECT count(*) FROM billing.refund_ticket_holds WHERE request_id=$1)`, requestID).Scan(&selected, &held); err != nil || selected == 0 || selected != held {
			return "", "", 0, ErrTicketRefundUnavailable
		}
		return existingKey, paymentIntent, amount, tx.Commit(ctx)
	}
	if status != "approved" || amount <= 0 {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	var selectedMinor int64
	var exceptionCount int
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(amount_minor),0) FROM billing.refund_request_tickets WHERE request_id=$1`, requestID).Scan(&selectedMinor); err != nil || selectedMinor != amount {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.refunds WHERE payment_id=$1 AND reconciliation_status='review_required'`, paymentID).Scan(&exceptionCount); err != nil || exceptionCount != 0 {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	var alreadyRefunded int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(round(sum(refund_amount)*100)::bigint,0) FROM billing.refunds WHERE payment_id=$1 AND status='succeeded'`, paymentID).Scan(&alreadyRefunded); err != nil || amount > paidMinor-alreadyRefunded {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	rows, err := tx.Query(ctx, `SELECT t.id,t.status::text,t.transferred_at IS NOT NULL,
		e.status::text,e.ends_at,s.event_ends_at_at_sale
		FROM billing.refund_request_tickets rt JOIN ticketing.tickets t ON t.id=rt.ticket_id
		JOIN ticketing.events e ON e.id=t.event_id
		LEFT JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=t.order_id
		WHERE rt.request_id=$1 AND t.order_id=$2 ORDER BY t.id FOR UPDATE OF t FOR SHARE OF e`, requestID, orderID)
	if err != nil {
		return "", "", 0, err
	}
	var ticketIDs []int64
	var invalid bool
	for rows.Next() {
		var ticketID int64
		var ticketStatus string
		var transferred bool
		var eventStatus string
		var currentEnd time.Time
		var saleEnd *time.Time
		if err = rows.Scan(&ticketID, &ticketStatus, &transferred, &eventStatus, &currentEnd, &saleEnd); err != nil {
			break
		}
		ticketIDs = append(ticketIDs, ticketID)
		if ticketStatus != "sold" || transferred {
			invalid = true
		}
		if reasonCode == "voluntary" && (saleEnd == nil || !time.Now().Before(*saleEnd) ||
			!time.Now().Before(currentEnd) ||
			(eventStatus != "published" && eventStatus != "sold_out" && eventStatus != "live")) {
			invalid = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return "", "", 0, err
	}
	if invalid || len(ticketIDs) == 0 {
		return "", "", 0, ErrTicketRefundUnavailable
	}
	for _, ticketID := range ticketIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO billing.refund_ticket_holds(ticket_id,request_id) VALUES ($1,$2)", ticketID, requestID); err != nil {
			return "", "", 0, ErrTicketRefundUnavailable
		}
	}
	key := "osmi-ticket-refund-" + requestUUID.String()
	if _, err := tx.Exec(ctx, `UPDATE billing.refund_requests SET status='processing',provider_idempotency_key=$2,
		processing_at=now(),updated_at=now() WHERE id=$1 AND status='approved'`, requestID, key); err != nil {
		return "", "", 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_request_audit(request_id,from_status,to_status,actor_user_id,note)
		VALUES ($1,'approved','processing',$2,'Ticket credentials held before provider call')`, requestID, actorID); err != nil {
		return "", "", 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", 0, err
	}
	return key, paymentIntent, amount, nil
}

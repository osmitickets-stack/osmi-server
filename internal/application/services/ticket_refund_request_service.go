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
	tickets repository.TicketRepository
	access  *BuyerAuthorizationService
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
		var ticketStatus, policy string
		var transferred bool
		err := tx.QueryRow(ctx, `SELECT t.id,t.customer_id,t.status::text,t.transferred_at IS NOT NULL,
			s.paid_minor,s.policy_version FROM ticketing.tickets t
			JOIN billing.ticket_price_snapshots s ON s.ticket_id=t.id AND s.order_id=t.order_id
			WHERE t.public_uuid=$1 AND t.order_id=$2 FOR UPDATE OF t`, id, orderID).
			Scan(&ticketID, &ticketOwner, &ticketStatus, &transferred, &amount, &policy)
		if err != nil || ticketStatus != "sold" || transferred || amount <= 0 || policy != "checkout-zero-fees-v1" ||
			(ticketOwner == nil) != (accountCustomerID == nil) ||
			(ticketOwner != nil && accountCustomerID != nil && *ticketOwner != *accountCustomerID) {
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
	if err := tx.QueryRow(ctx, `SELECT id,order_id,payment_id FROM billing.refund_requests WHERE public_uuid=$1`, requestUUID).
		Scan(&requestID, &orderID, &paymentID); err != nil {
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
	rows, err := tx.Query(ctx, `SELECT t.id,t.status::text,t.transferred_at IS NOT NULL
		FROM billing.refund_request_tickets rt JOIN ticketing.tickets t ON t.id=rt.ticket_id
		WHERE rt.request_id=$1 AND t.order_id=$2 ORDER BY t.id FOR UPDATE OF t`, requestID, orderID)
	if err != nil {
		return "", "", 0, err
	}
	var ticketIDs []int64
	var invalid bool
	for rows.Next() {
		var ticketID int64
		var ticketStatus string
		var transferred bool
		if err = rows.Scan(&ticketID, &ticketStatus, &transferred); err != nil {
			break
		}
		ticketIDs = append(ticketIDs, ticketID)
		if ticketStatus != "sold" || transferred {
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

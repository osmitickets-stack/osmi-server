package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
)

type isolatedRefundNoticeSender struct{ calls int }

type isolatedGuestChallengeSender struct {
	mu              sync.Mutex
	calls           int
	uncertain       bool
	recipient, code string
	attempt         uuid.UUID
}

func (s *isolatedGuestChallengeSender) SendRefundGuestChallenge(recipient, code string, attempt uuid.UUID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.recipient = recipient
	s.code = code
	s.attempt = attempt
	if s.uncertain {
		return "", context.DeadlineExceeded
	}
	return "ses-isolated-guest", nil
}

func (s *isolatedRefundNoticeSender) SendRefundNotice(_ string, _ string, _ string, _ uuid.UUID) (string, error) {
	s.calls++
	if s.calls == 2 {
		return "", context.DeadlineExceeded
	}
	return fmt.Sprintf("ses-refund-notice-%d", s.calls), nil
}

type isolatedRefundProvider struct {
	result          repository.StripeRefund
	err             error
	calls           int
	key             string
	paymentIntent   string
	amount          int64
	folio           string
	listCalls       int
	inspectionCalls atomic.Int32
}

func (p *isolatedRefundProvider) RetrieveRefund(_ context.Context, id string) (repository.StripeRefund, error) {
	p.inspectionCalls.Add(1)
	if p.err != nil {
		return repository.StripeRefund{}, p.err
	}
	if p.result.ID != id {
		return repository.StripeRefund{}, fmt.Errorf("unknown synthetic refund")
	}
	result := p.result
	if p.paymentIntent != "" {
		result.PaymentIntentID, result.AmountMinor, result.RequestPublicID = p.paymentIntent, p.amount, p.folio
	}
	return result, nil
}

func (p *isolatedRefundProvider) ListRefundsForPaymentIntent(_ context.Context, paymentIntent string) ([]repository.StripeRefund, error) {
	p.listCalls++
	if p.err != nil {
		return nil, p.err
	}
	if p.paymentIntent != paymentIntent {
		return nil, fmt.Errorf("unknown synthetic payment")
	}
	if p.result.ID == "" {
		return []repository.StripeRefund{}, nil
	}
	result := p.result
	result.PaymentIntentID, result.AmountMinor, result.RequestPublicID = p.paymentIntent, p.amount, p.folio
	return []repository.StripeRefund{result}, nil
}

func (p *isolatedRefundProvider) CreateRefund(_ context.Context, paymentIntent string, amount int64, key, folio string) (repository.StripeRefund, error) {
	p.calls++
	if p.key != "" && p.key != key {
		return repository.StripeRefund{}, fmt.Errorf("idempotency key changed")
	}
	p.key = key
	p.paymentIntent, p.amount, p.folio = paymentIntent, amount, folio
	if p.err != nil {
		return repository.StripeRefund{}, p.err
	}
	result := p.result
	result.PaymentIntentID, result.AmountMinor, result.RequestPublicID = paymentIntent, amount, folio
	return result, nil
}

func TestGuestTicketRefundRequestUsesPrivateProofAndExactPriceIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 1)
	providerID := ensureStripeTestProvider(t, pool)
	var typePublicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&typePublicID); err != nil {
		t.Fatal(err)
	}
	_, signer := newCheckInTestService(t)
	orders := postgres.NewOrderRepository(pool)
	customers := postgres.NewCustomerRepository(pool)
	tickets := postgres.NewTicketRepository(pool)
	createOrder := NewOrderService(orders, customers, postgres.NewTicketTypeRepository(pool), tickets, signer)
	proof := testCheckoutProof()
	buyerEmail := fmt.Sprintf("a5-refund-request-%d@example.invalid", time.Now().UnixNano())
	order, issued, err := createOrder.CreateOrder(ctx, &orderdto.CreateOrderRequest{
		CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: proof, CustomerEmail: buyerEmail,
		Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: typePublicID, Quantity: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var requestID int64
	var rejectedRequestID int64
	var syntheticAdminID int64
	var externalRefundID int64
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		mailboxHash := sha256.Sum256([]byte(strings.ToLower(buyerEmail)))
		if _, err := pool.Exec(cleanup, `DELETE FROM notifications.email_suppressions WHERE recipient_sha256=$1`, fmt.Sprintf("%x", mailboxHash)); err != nil {
			t.Error(err)
		}
		if externalRefundID != 0 {
			if _, err := pool.Exec(cleanup, `DELETE FROM billing.refund_review_cases WHERE refund_id=$1`, externalRefundID); err != nil {
				t.Error(err)
			}
			if _, err := pool.Exec(cleanup, `DELETE FROM billing.refunds WHERE id=$1`, externalRefundID); err != nil {
				t.Error(err)
			}
		}
		if requestID != 0 {
			if _, err := pool.Exec(cleanup, `DELETE FROM billing.refund_review_cases WHERE request_id=$1`, requestID); err != nil {
				t.Error(err)
			}
			if _, err := pool.Exec(cleanup, `DELETE FROM billing.refunds WHERE request_id=$1`, requestID); err != nil {
				t.Error(err)
			}
			for _, q := range []string{
				`DELETE FROM billing.refund_request_audit WHERE request_id=$1`,
				`DELETE FROM billing.refund_ticket_holds WHERE request_id=$1`,
				`DELETE FROM billing.refund_ticket_claims WHERE request_id=$1`,
				`DELETE FROM billing.refund_request_tickets WHERE request_id=$1`,
				`DELETE FROM billing.refund_requests WHERE id=$1`,
			} {
				if _, err := pool.Exec(cleanup, q, requestID); err != nil {
					t.Error(err)
				}
			}
		}
		if rejectedRequestID != 0 {
			if _, err := pool.Exec(cleanup, `DELETE FROM billing.refund_review_cases WHERE request_id=$1`, rejectedRequestID); err != nil {
				t.Error(err)
			}
			for _, q := range []string{
				`DELETE FROM billing.refund_request_audit WHERE request_id=$1`,
				`DELETE FROM billing.refund_request_tickets WHERE request_id=$1`,
				`DELETE FROM billing.refund_requests WHERE id=$1`,
			} {
				if _, err := pool.Exec(cleanup, q, rejectedRequestID); err != nil {
					t.Error(err)
				}
			}
		}
		for _, q := range []string{
			`DELETE FROM billing.payments WHERE order_id=$1`,
			`DELETE FROM billing.ticket_price_snapshots WHERE order_id=$1`,
			`DELETE FROM ticketing.tickets WHERE order_id=$1`,
			`DELETE FROM billing.order_items WHERE order_id=$1`,
			`DELETE FROM billing.orders WHERE id=$1`,
		} {
			if _, err := pool.Exec(cleanup, q, order.ID); err != nil {
				t.Error(err)
			}
		}
		if syntheticAdminID != 0 {
			if _, err := pool.Exec(cleanup, `DELETE FROM auth.users WHERE id=$1`, syntheticAdminID); err != nil {
				t.Error(err)
			}
		}
	})
	if len(issued) != 1 {
		t.Fatal("expected one synthetic ticket")
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET status='sold',sold_at=now() WHERE order_id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.ticket_types SET reserved_quantity=0,sold_quantity=1 WHERE id=$1`, typeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='completed',payment_status='paid' WHERE id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO billing.payments(order_id,provider_id,provider_transaction_id,amount,currency,status)
		VALUES ($1,$2,$3,10,'MXN','completed')`, order.ID, providerID, fmt.Sprintf("pi_a5_request_%d", order.ID)); err != nil {
		t.Fatal(err)
	}
	auth := NewBuyerAuthorizationService(postgres.NewUserRepository(pool), customers)
	auth.SetOrderRepo(orders)
	request := NewTicketRefundRequestService(tickets, auth)
	if _, _, err := request.Submit(ctx, order.PublicID, "", []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("order ID alone requested refund: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET metadata=jsonb_set(metadata,'{checkout_proof_expires_at}',to_jsonb('2000-01-01T00:00:00Z'::text)) WHERE id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("expired guest proof requested refund: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET metadata=jsonb_set(metadata,'{checkout_proof_expires_at}',to_jsonb($2::text)) WHERE id=$1`,
		order.ID, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{uuid.NewString()}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("unrelated ticket requested refund: %v", err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID, issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("duplicate ticket selection accepted: %v", err)
	}
	if _, _, err := request.ListEligible(ctx, order.PublicID, "", 1, 20); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("order ID alone listed refundable tickets: %v", err)
	}
	eligible, nextPage, err := request.ListEligible(ctx, order.PublicID, proof, 1, 20)
	if err != nil || nextPage != 0 || len(eligible) != 1 || eligible[0].TicketID != issued[0].PublicID ||
		eligible[0].OrderID != order.PublicID || eligible[0].PaidMinor != 1000 || !eligible[0].VoluntaryAvailable {
		t.Fatalf("private eligible ticket list is incorrect: %+v next=%d err=%v", eligible, nextPage, err)
	}
	if _, _, err := request.ListEligible(ctx, "", "", 1, 20); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("anonymous account list exposed tickets: %v", err)
	}
	var eventID int64
	var originalStart, originalEnd time.Time
	if err := pool.QueryRow(ctx, `SELECT e.id,e.starts_at,e.ends_at FROM ticketing.events e
		JOIN ticketing.ticket_types tt ON tt.event_id=e.id WHERE tt.id=$1`, typeID).Scan(&eventID, &originalStart, &originalEnd); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET starts_at=now()-interval '3 hours',ends_at=now()-interval '1 hour' WHERE id=$1`, eventID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("ended event accepted ordinary voluntary refund: %v", err)
	}
	endedOptions, _, err := request.ListEligible(ctx, order.PublicID, proof, 1, 20)
	if err != nil || len(endedOptions) != 1 || endedOptions[0].VoluntaryAvailable {
		t.Fatalf("ended event offered voluntary refund: %+v err=%v", endedOptions, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET starts_at=$2,ends_at=$3,status='completed' WHERE id=$1`, eventID, originalStart, originalEnd); err != nil {
		t.Fatal(err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("completed event accepted ordinary voluntary refund: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET status='published' WHERE id=$1`, eventID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.ticket_price_snapshots SET event_ends_at_at_sale=now()-interval '1 hour' WHERE ticket_id=$1`, issued[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("historical event end bypassed by current schedule: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.ticket_price_snapshots SET event_ends_at_at_sale=$2 WHERE ticket_id=$1`, issued[0].ID, originalEnd); err != nil {
		t.Fatal(err)
	}
	var adminPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash,is_active,is_superuser)
		VALUES ($1,'synthetic-test-only',true,true) RETURNING id,public_uuid::text`,
		fmt.Sprintf("a5-refund-admin-%d@example.invalid", time.Now().UnixNano())).Scan(&syntheticAdminID, &adminPublicID); err != nil {
		t.Fatal(err)
	}
	adminCtx := osmicontext.WithUserID(ctx, adminPublicID)
	rejectedFolio, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM billing.refund_requests WHERE public_uuid=$1`, rejectedFolio).Scan(&rejectedRequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.Get(ctx, rejectedFolio, ""); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("public folio alone exposed refund details: %v", err)
	}
	if _, err := request.Get(ctx, uuid.NewString(), proof); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("unknown folio exposed refund details: %v", err)
	}
	initialView, err := request.Get(ctx, rejectedFolio, proof)
	if err != nil || initialView.Folio != rejectedFolio || initialView.OrderID != order.PublicID ||
		initialView.Status != "requested" || initialView.RequestedMinor != 1000 || len(initialView.Tickets) != 1 ||
		initialView.Tickets[0].TicketID != issued[0].PublicID || initialView.Tickets[0].AmountMinor != 1000 {
		t.Fatalf("private refund receipt is incomplete: %+v err=%v", initialView, err)
	}
	if len(initialView.History) != 1 || initialView.History[0].Status != "requested" || initialView.History[0].ChangedAt.IsZero() {
		t.Fatalf("private refund history did not record request: %+v", initialView.History)
	}
	if _, err := request.GetForAdmin(ctx, rejectedFolio); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("guest read admin refund view: %v", err)
	}
	if _, err := request.GetForAdmin(adminCtx, rejectedFolio); err != nil {
		t.Fatalf("active admin cannot read refund: %v", err)
	}
	if _, err := request.ListAdminQueue(ctx, 1, 20); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("guest listed the refund administration queue: %v", err)
	}
	queue, err := request.ListAdminQueue(adminCtx, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range queue.Requests {
		if item.Folio == rejectedFolio {
			found = item.OrderID == order.PublicID && item.Status == "requested" && item.RequestedMinor == 1000 && item.TicketCount == 1
		}
	}
	if !found {
		t.Fatal("active administrator queue omitted or misstated the requested ticket refund")
	}
	externalID := fmt.Sprintf("re_a5_external_%d", order.ID)
	if err := pool.QueryRow(ctx, `INSERT INTO billing.refunds
		(payment_id,order_id,refund_amount,currency,status,provider_refund_id,reconciliation_status)
		SELECT id,order_id,0.01,'MXN','pending',$2,'review_required' FROM billing.payments WHERE order_id=$1
		RETURNING id`, order.ID, externalID).Scan(&externalRefundID); err != nil {
		t.Fatal(err)
	}
	queue, err = request.ListAdminQueue(adminCtx, 1, 20)
	if err != nil || len(queue.Exceptions) != 1 || queue.Exceptions[0].ProviderRefundID != externalID ||
		queue.Exceptions[0].OrderID != order.PublicID || queue.Exceptions[0].AmountMinor != 1 ||
		queue.Exceptions[0].ReviewOwner != "Equipo administrador" || queue.UnassignedReviewCases < 1 {
		t.Fatalf("external financial exception was not visible and exact: %+v err=%v", queue, err)
	}
	var externalReviewRole, externalReviewStatus string
	if err := pool.QueryRow(ctx, `SELECT owner_role,status FROM billing.refund_review_cases
		WHERE refund_id=$1`, externalRefundID).Scan(&externalReviewRole, &externalReviewStatus); err != nil ||
		externalReviewRole != "admin" || externalReviewStatus != "open" {
		t.Fatalf("external exception had no durable operations case: role=%s status=%s err=%v", externalReviewRole, externalReviewStatus, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM billing.refund_review_cases WHERE refund_id=$1`, externalRefundID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM billing.refunds WHERE id=$1`, externalRefundID); err != nil {
		t.Fatal(err)
	}
	externalRefundID = 0
	if err := request.Reject(ctx, rejectedFolio, "Synthetic denial"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("guest rejected their own request: %v", err)
	}
	if err := request.Reject(adminCtx, rejectedFolio, "Synthetic denial"); err != nil {
		t.Fatal(err)
	}
	rejectedView, err := request.Get(ctx, rejectedFolio, proof)
	if err != nil || rejectedView.Status != "rejected" || rejectedView.RejectionReason != "Synthetic denial" || rejectedView.CompletedAt == nil {
		t.Fatalf("rejection receipt is incomplete: %+v err=%v", rejectedView, err)
	}
	if len(rejectedView.History) != 2 || rejectedView.History[0].Status != "requested" || rejectedView.History[1].Status != "rejected" {
		t.Fatalf("private refund history did not record rejection: %+v", rejectedView.History)
	}
	var noticeCount int
	var safeNotice bool
	if err := pool.QueryRow(ctx, `SELECT count(*),coalesce(bool_and(status='pending' AND
		position($2 in body)>0 AND position('10.00 MXN' in body)>0 AND
		position('pi_' in body)=0 AND position('qr_code' in body)=0),false)
		FROM notifications.messages WHERE refund_audit_id IN
		(SELECT id FROM billing.refund_request_audit WHERE request_id=$1)`, rejectedRequestID, issued[0].PublicID).Scan(&noticeCount, &safeNotice); err != nil || noticeCount != 2 || !safeNotice {
		t.Fatalf("refund notices were missing or exposed internal data: count=%d safe=%t err=%v", noticeCount, safeNotice, err)
	}
	// A transport timeout is uncertain; the job must not schedule another send.
	sender := &isolatedRefundNoticeSender{}
	dispatcher := email.NewRefundNoticeDispatcher(pool, sender)
	for i := 0; i < 2; i++ {
		if processed, _ := dispatcher.ProcessOne(ctx); !processed {
			t.Fatal("missing synthetic refund notice")
		}
	}
	if processed, err := dispatcher.ProcessOne(ctx); err != nil || processed || sender.calls != 2 {
		t.Fatalf("uncertain notice was blindly retried: processed=%t calls=%d err=%v", processed, sender.calls, err)
	}
	var accepted, uncertain int
	var uncertainAttempt uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='accepted'),
		count(*) FILTER (WHERE status='acceptance_unknown'),
		max(current_attempt_id::text) FILTER (WHERE status='acceptance_unknown')
		FROM notifications.messages WHERE refund_audit_id IN
		(SELECT id FROM billing.refund_request_audit WHERE request_id=$1)`, rejectedRequestID).Scan(&accepted, &uncertain, &uncertainAttempt); err != nil || accepted != 1 || uncertain != 1 {
		t.Fatalf("refund notice acceptance states incorrect: accepted=%d uncertain=%d err=%v", accepted, uncertain, err)
	}
	t.Setenv("OSMI_TICKET_REFUNDS_ENABLED", "true")
	feedback := &email.SESEvent{EventType: "Delivery", AttemptID: uncertainAttempt}
	feedback.Mail.MessageID = "ses-confirmed-refund-notice"
	feedback.Mail.Destination = []string{buyerEmail}
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, feedback); err != nil {
		t.Fatalf("refund notice feedback: %v", err)
	}
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, feedback); err != nil {
		t.Fatalf("duplicate refund notice feedback: %v", err)
	}
	var delivered, acceptedAfter int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='delivered'),count(*) FILTER (WHERE status='accepted')
		FROM notifications.messages WHERE refund_audit_id IN
		(SELECT id FROM billing.refund_request_audit WHERE request_id=$1)`, rejectedRequestID).Scan(&delivered, &acceptedAfter); err != nil || delivered != 1 || acceptedAfter != 1 {
		t.Fatalf("SES delivery did not reconcile only the matching notice: delivered=%d accepted=%d err=%v", delivered, acceptedAfter, err)
	}
	var rejectedState string
	var rejectedClaims int
	if err := pool.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM billing.refund_ticket_claims WHERE request_id=$1)
		FROM billing.refund_requests WHERE id=$1`, rejectedRequestID).Scan(&rejectedState, &rejectedClaims); err != nil {
		t.Fatal(err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || held || rejectedState != "rejected" || rejectedClaims != 0 {
		t.Fatalf("rejection did not release only claim: status=%s claims=%d held=%t err=%v", rejectedState, rejectedClaims, held, err)
	}
	eligible, _, err = request.ListEligible(ctx, order.PublicID, proof, 1, 20)
	if err != nil || len(eligible) != 1 {
		t.Fatalf("rejection did not restore eligible option: %+v err=%v", eligible, err)
	}
	type outcome struct {
		folio  string
		amount int64
		err    error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			folio, amount, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary")
			results <- outcome{folio, amount, err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var folio string
	var amount int64
	successes, denied := 0, 0
	for result := range results {
		if result.err == nil {
			successes++
			folio, amount = result.folio, result.amount
		} else if errors.Is(result.err, ErrTicketRefundUnavailable) {
			denied++
		} else {
			t.Fatal(result.err)
		}
	}
	if successes != 1 || denied != 1 {
		t.Fatalf("concurrent same-ticket requests: success=%d denied=%d", successes, denied)
	}
	if _, err := uuid.Parse(folio); err != nil || amount != 1000 {
		t.Fatalf("refund folio or exact cents invalid: %s/%d/%v", folio, amount, err)
	}
	var state, ticketState, orderState string
	var selectedAmount, holds, claims int64
	if err := pool.QueryRow(ctx, `SELECT r.id,r.status,rt.amount_minor,
		(SELECT count(*) FROM billing.refund_ticket_holds WHERE request_id=r.id),
		(SELECT count(*) FROM billing.refund_ticket_claims WHERE request_id=r.id),
		(SELECT status::text FROM ticketing.tickets WHERE id=rt.ticket_id),
		(SELECT status::text FROM billing.orders WHERE id=r.order_id)
		FROM billing.refund_requests r JOIN billing.refund_request_tickets rt ON rt.request_id=r.id WHERE r.public_uuid=$1`, folio).
		Scan(&requestID, &state, &selectedAmount, &holds, &claims, &ticketState, &orderState); err != nil {
		t.Fatal(err)
	}
	if state != "requested" || selectedAmount != 1000 || holds != 0 || claims != 1 || ticketState != "sold" || orderState != "completed" {
		t.Fatalf("new request changed ticket or payment: %s/%d holds=%d claims=%d ticket=%s order=%s", state, selectedAmount, holds, claims, ticketState, orderState)
	}
	eligible, _, err = request.ListEligible(ctx, order.PublicID, proof, 1, 20)
	if err != nil || len(eligible) != 0 {
		t.Fatalf("claimed ticket remained eligible for duplicate request: %+v err=%v", eligible, err)
	}
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("second live request for same ticket accepted: %v", err)
	}
	if err := request.Approve(ctx, folio, "osmi"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("guest approved their own refund: %v", err)
	}
	if err := request.Approve(adminCtx, folio, "osmi"); err != nil {
		t.Fatal(err)
	}
	var approvedState string
	if err := pool.QueryRow(ctx, `SELECT status FROM billing.refund_requests WHERE id=$1`, requestID).Scan(&approvedState); err != nil {
		t.Fatal(err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || held || approvedState != "approved" {
		t.Fatalf("approval blocked QR before processing: status=%s held=%t err=%v", approvedState, held, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET status='completed' WHERE id=$1`, eventID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := request.BeginProcessing(adminCtx, folio); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("event completed after approval still started voluntary refund: %v", err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || held {
		t.Fatalf("blocked processing created a hold: hold=%t err=%v", held, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET status='published' WHERE id=$1`, eventID); err != nil {
		t.Fatal(err)
	}
	key, intent, processingAmount, err := request.BeginProcessing(adminCtx, folio)
	if err != nil {
		t.Fatal(err)
	}
	secondKey, secondIntent, secondAmount, err := request.BeginProcessing(adminCtx, folio)
	if err != nil || secondKey != key || secondIntent != intent || secondAmount != processingAmount {
		t.Fatalf("processing retry changed refund identity: %s/%s/%d err=%v", secondKey, secondIntent, secondAmount, err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || !held || processingAmount != 1000 || key == "" || intent == "" {
		t.Fatalf("processing did not hold exact ticket before provider call: held=%t amount=%d err=%v", held, processingAmount, err)
	}
	checkTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tickets.CheckInTx(ctx, checkTx, issued[0].ID, time.Now(), "qr_code", "isolated", nil); !errors.Is(err, repository.ErrTicketNotAvailable) {
		t.Fatalf("approved processing hold allowed check-in: %v", err)
	}
	if err := checkTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	provider := &isolatedRefundProvider{err: fmt.Errorf("synthetic connection loss")}
	request.SetExecutionProvider(provider, postgres.NewPaymentRepository(pool))
	if err := request.ExecuteProviderRefund(adminCtx, folio); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("uncertain provider outcome was treated as settled: %v", err)
	}
	var refundRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM billing.refunds WHERE request_id=$1`, requestID).Scan(&refundRows); err != nil {
		t.Fatal(err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || !held || refundRows != 0 {
		t.Fatalf("uncertain result released QR or invented ledger row: hold=%t refunds=%d err=%v", held, refundRows, err)
	}
	var reviewStatus string
	var reviewOwner int64
	var reviewDue bool
	if err := pool.QueryRow(ctx, `SELECT status,owner_user_id,due_at>opened_at
		FROM billing.refund_review_cases WHERE request_id=$1`, requestID).Scan(&reviewStatus, &reviewOwner, &reviewDue); err != nil ||
		reviewStatus != "open" || reviewOwner != syntheticAdminID || !reviewDue {
		t.Fatalf("uncertain refund lost assigned, dated review: status=%s owner_match=%t due=%t err=%v", reviewStatus, reviewOwner == syntheticAdminID, reviewDue, err)
	}
	if err := request.holdRefundForReview(adminCtx, uuid.MustParse(folio)); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("repeated review action was not idempotent: %v", err)
	}
	var reviewCount, openAlerts int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM billing.refund_review_cases WHERE request_id=$1),
		(SELECT open_cases FROM billing.refund_review_alert_counts)`, requestID).Scan(&reviewCount, &openAlerts); err != nil ||
		reviewCount != 1 || openAlerts < 1 {
		t.Fatalf("financial review case duplicated or absent from alert aggregate: cases=%d alerts=%d err=%v", reviewCount, openAlerts, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_review_cases SET due_at=now()-interval '1 minute' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	queue, err = request.ListAdminQueue(adminCtx, 1, 20)
	if err != nil || queue.OpenReviewCases < 1 || queue.OverdueReviewCases < 1 {
		t.Fatalf("overdue financial case was not visible: queue=%+v err=%v", queue, err)
	}
	foundReview := false
	for _, item := range queue.Requests {
		if item.Folio == folio {
			foundReview = item.ReviewOwner == "Administrador asignado" && item.ReviewOverdue && item.ReviewDueAt != nil
		}
	}
	if !foundReview {
		t.Fatalf("assigned overdue case missing from administrator queue: %+v", queue.Requests)
	}
	provider.err = nil
	provider.result = repository.StripeRefund{ID: "re_a5_synthetic_" + folio, Currency: "MXN", Status: "pending"}
	if err := request.ExecuteProviderRefund(adminCtx, folio); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 2 || provider.key != key {
		t.Fatalf("provider retry changed key or call count: %+v", provider)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || !held {
		t.Fatalf("pending refund released QR: hold=%t err=%v", held, err)
	}
	if err := request.ResolveLinkedRefund(adminCtx, folio, "Synthetic provider inspection"); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("pending provider refund was treated as final: %v", err)
	}
	provider.result.ID = ""
	if err := request.ResolveLinkedRefund(adminCtx, folio, "Synthetic missing provider result"); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("missing provider refund released selected ticket: %v", err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || !held || provider.calls != 2 {
		t.Fatalf("uncertain provider read retried or released ticket: hold=%t calls=%d err=%v", held, provider.calls, err)
	}
	provider.result.ID = "re_a5_synthetic_" + folio
	lateFailure := repository.StripeRefund{ID: provider.result.ID, PaymentIntentID: intent,
		RequestPublicID: folio, AmountMinor: 1000, Currency: "MXN", Status: "failed"}
	if err := postgres.NewPaymentRepository(pool).ReconcileStripeRefund(ctx, lateFailure); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("late failed webhook did not retain financial review: %v", err)
	}
	unverifiedSuccess := lateFailure
	unverifiedSuccess.Status = "succeeded"
	if err := postgres.NewPaymentRepository(pool).ReconcileStripeRefund(ctx, unverifiedSuccess); err == nil {
		t.Fatal("unverified webhook overrode a prior provider failure")
	}
	provider.result.Status = "succeeded"
	if err := request.ResolveLinkedRefund(adminCtx, folio, "Synthetic provider success verified"); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 2 || provider.listCalls != 3 || provider.inspectionCalls.Load() != 2 {
		t.Fatalf("manual read unexpectedly created another refund: create=%d list=%d retrieve=%d", provider.calls, provider.listCalls, provider.inspectionCalls.Load())
	}
	var finalTicket, finalRequest, finalPayment, finalOrder string
	if err := pool.QueryRow(ctx, `SELECT t.status::text,r.status,p.status,o.status::text FROM ticketing.tickets t
		JOIN billing.refund_requests r ON r.order_id=t.order_id
		JOIN billing.payments p ON p.id=r.payment_id JOIN billing.orders o ON o.id=r.order_id
		WHERE r.id=$1 AND t.id=$2`, requestID, issued[0].ID).Scan(&finalTicket, &finalRequest, &finalPayment, &finalOrder); err != nil {
		t.Fatal(err)
	}
	if finalTicket != "refunded" || finalRequest != "succeeded" || finalPayment != "refunded" || finalOrder != "refunded" {
		t.Fatalf("provider success did not reconcile ticket and finance: %s/%s/%s/%s", finalTicket, finalRequest, finalPayment, finalOrder)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM billing.refund_review_cases WHERE request_id=$1`, requestID).Scan(&reviewStatus); err != nil || reviewStatus != "resolved" {
		t.Fatalf("settled provider result left an open financial case: %s %v", reviewStatus, err)
	}
	if held, err := tickets.IsRefundHeld(ctx, issued[0].ID); err != nil || held {
		t.Fatalf("settled refund left temporary hold: hold=%t err=%v", held, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE auth.users SET is_active=false WHERE id=$1`, syntheticAdminID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := request.BeginProcessing(adminCtx, folio); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("inactive administrator retried refund processing: %v", err)
	}
	if _, err := request.ListAdminQueue(adminCtx, 1, 20); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("inactive administrator retained refund queue access: %v", err)
	}
	// A guest's checkout proof expires after 24 hours. An email challenge grants
	// bounded access only to this refund, not to another request on the order.
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET metadata=jsonb_set(metadata,
		'{checkout_proof_expires_at}',to_jsonb('2020-01-01T00:00:00Z'::text)) WHERE id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.Get(ctx, folio, proof); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("expired checkout proof retained access: %v", err)
	}
	challenge := &isolatedGuestChallengeSender{}
	guestDispatcher := email.NewRefundGuestDispatcher(pool, challenge)
	if err := request.StartGuestAccess(ctx, uuid.NewString(), buyerEmail); err != nil {
		t.Fatal(err)
	}
	if err := request.StartGuestAccess(ctx, folio, "other@example.invalid"); err != nil {
		t.Fatal(err)
	}
	if processed, err := guestDispatcher.ProcessOne(ctx); err != nil || processed || challenge.calls != 0 {
		t.Fatalf("unknown or wrong mailbox queued a challenge: %v", err)
	}
	if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil {
		t.Fatal(err)
	}
	var pending bool
	if err := pool.QueryRow(ctx, `SELECT challenge_delivery_status='pending' AND challenge_hash IS NULL
		AND challenge_attempt_id IS NULL FROM billing.refund_guest_access WHERE request_id=$1`, requestID).Scan(&pending); err != nil || !pending {
		t.Fatalf("Server did not persist a pending request without a code: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access
		SET challenge_expires_at=now()-interval '1 second', updated_at=now()-interval '2 minutes'
		WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if processed, err := guestDispatcher.ProcessOne(ctx); err != nil || processed || challenge.calls != 0 {
		t.Fatalf("offline Worker sent a code after queue expiry: %v", err)
	}
	if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil {
		t.Fatal(err)
	}
	// Simulate a killed process after its durable reservation commit and before
	// any SES result. An expired sending lease can only become uncertain.
	crashedAttempt := uuid.New()
	crashedCode := strings.Repeat("c", 43)
	crashedDigest := sha256.Sum256([]byte(crashedCode))
	if _, err := pool.Exec(ctx, `WITH crashed AS (
		UPDATE billing.refund_guest_access SET challenge_hash=$2,challenge_attempt_id=$3,
		  challenge_delivery_status='sending',challenge_send_lease_until=now()-interval '1 second'
		WHERE request_id=$1 RETURNING request_id,challenge_recipient_sha256
	) INSERT INTO billing.refund_guest_send_attempts(id,request_id,recipient_sha256,status)
	  SELECT $3,request_id,challenge_recipient_sha256,'sending' FROM crashed`,
		requestID, crashedDigest[:], crashedAttempt); err != nil {
		t.Fatal(err)
	}
	if err := guestDispatcher.HoldExpiredLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT a.challenge_delivery_status=s.status
		AND s.status='acceptance_unknown' AND a.challenge_send_lease_until IS NULL
		FROM billing.refund_guest_access a JOIN billing.refund_guest_send_attempts s ON s.id=a.challenge_attempt_id
		WHERE a.request_id=$1`, requestID).Scan(&pending); err != nil || !pending {
		t.Fatalf("killed Worker's committed attempt was not retained as uncertain: %v", err)
	}
	if processed, err := guestDispatcher.ProcessOne(ctx); err != nil || processed || challenge.calls != 0 {
		t.Fatalf("restart resent a committed attempt: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access
		SET challenge_window_at=now()-interval '1 hour',updated_at=now()-interval '2 minutes' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil {
		t.Fatal(err)
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, crashedCode); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("a superseded attempt still granted access")
	}
	workerResults := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			worker := email.NewRefundGuestDispatcher(pool, challenge)
			_, err := worker.ProcessOne(ctx)
			workerResults <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-workerResults; err != nil {
			t.Fatal(err)
		}
	}
	if challenge.calls != 1 || challenge.recipient != buyerEmail || len(challenge.code) != 43 || challenge.attempt == uuid.Nil {
		t.Fatal("guest challenge did not use the original purchase channel")
	}
	if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil || challenge.calls != 1 {
		t.Fatalf("immediate duplicate challenge was sent: calls=%d err=%v", challenge.calls, err)
	}
	challengeFeedback := &email.SESEvent{EventType: "Delivery", AttemptID: challenge.attempt}
	challengeFeedback.Mail.MessageID = "ses-isolated-guest"
	challengeFeedback.Mail.Destination = []string{"other@example.invalid"}
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, challengeFeedback); err == nil {
		t.Fatal("guest challenge feedback from another recipient was accepted")
	}
	challengeFeedback.Mail.Destination = []string{buyerEmail}
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, challengeFeedback); err != nil {
		t.Fatalf("guest challenge delivery was not recorded: %v", err)
	}
	var challengeDelivery string
	if err := pool.QueryRow(ctx, `SELECT challenge_delivery_status FROM billing.refund_guest_access WHERE request_id=$1`, requestID).Scan(&challengeDelivery); err != nil || challengeDelivery != "delivered" {
		t.Fatalf("guest challenge delivery state incorrect: %s %v", challengeDelivery, err)
	}
	if _, err := request.GetWithGuestToken(ctx, folio, "", "wrong"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("folio plus invalid token granted access")
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, strings.Repeat("x", 43)); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("wrong challenge code was accepted")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_expires_at=now()-interval '1 second' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, challenge.code); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("expired guest code granted access")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_expires_at=now()+interval '15 minutes' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	token, err := request.VerifyGuestAccess(ctx, folio, challenge.code)
	if err != nil || len(token) != 43 {
		t.Fatalf("valid guest challenge failed: %v", err)
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, challenge.code); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("challenge code was reusable")
	}
	if view, err := request.GetWithGuestToken(ctx, folio, "", token); err != nil || view.Folio != folio {
		t.Fatalf("scoped guest token could not read its request: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET access_expires_at=now()-interval '1 second' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.GetWithGuestToken(ctx, folio, "", token); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("expired guest token granted access")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET access_expires_at=now()+interval '30 minutes' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.GetWithGuestToken(ctx, rejectedFolio, "", token); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("guest token read another request on the order")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET access_uses=20 WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := request.GetWithGuestToken(ctx, folio, "", token); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("exhausted guest token retained access")
	}
	oldAttempt, oldCode := challenge.attempt, challenge.code
	for i := 0; i < 3; i++ {
		if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET updated_at=now()-interval '2 minutes' WHERE request_id=$1`, requestID); err != nil {
			t.Fatal(err)
		}
		if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil {
			t.Fatal(err)
		}
		challenge.uncertain = i == 0
		if _, err := guestDispatcher.ProcessOne(ctx); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := pool.QueryRow(ctx, `SELECT challenge_delivery_status FROM billing.refund_guest_access
				WHERE request_id=$1`, requestID).Scan(&challengeDelivery); err != nil || challengeDelivery != "acceptance_unknown" {
				t.Fatalf("uncertain send was not retained: %v", err)
			}
			if processed, err := guestDispatcher.ProcessOne(ctx); err != nil || processed || challenge.calls != 2 {
				t.Fatalf("worker retried an uncertain send: %v", err)
			}
		}
	}
	if challenge.calls != 3 {
		t.Fatalf("hourly challenge cap failed: sends=%d", challenge.calls)
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, oldCode); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("previous code survived a new request")
	}
	challengeFeedback.AttemptID = oldAttempt
	t.Setenv("OSMI_TICKET_REFUNDS_ENABLED", "false")
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, challengeFeedback); err != nil {
		t.Fatalf("late feedback for superseded send while flag is off: %v", err)
	}
	t.Setenv("OSMI_TICKET_REFUNDS_ENABLED", "true")
	if err := pool.QueryRow(ctx, `SELECT challenge_delivery_status FROM billing.refund_guest_access
		WHERE request_id=$1`, requestID).Scan(&challengeDelivery); err != nil || challengeDelivery != "accepted" {
		t.Fatalf("late feedback altered the current attempt: %v", err)
	}
	for i := 0; i < 4; i++ {
		if _, err := request.VerifyGuestAccess(ctx, folio, strings.Repeat("z", 43)); !errors.Is(err, ErrTicketRefundUnavailable) {
			t.Fatal("wrong challenge accepted")
		}
	}
	if _, err := request.VerifyGuestAccess(ctx, folio, challenge.code); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatal("exhausted challenge permitted access")
	}
	// A permanent bounce of the latest challenge suppresses only this mailbox.
	// The generic recovery response remains unchanged and no new mail is sent.
	bounceJSON := fmt.Sprintf(`{"eventType":"Bounce","mail":{"messageId":"ses-isolated-guest","destination":[%q],"tags":{"osmi_attempt_id":[%q]}},"bounce":{"bounceType":"Permanent","bouncedRecipients":[{"emailAddress":%q}]}}`, buyerEmail, challenge.attempt.String(), buyerEmail)
	bounce, err := email.DecodeSESEvent([]byte(bounceJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := email.NewTicketEmailOutbox(pool).RecordSESEvent(ctx, bounce); err != nil {
		t.Fatalf("permanent challenge bounce was not recorded: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.refund_guest_access SET challenge_window_count=0,
		updated_at=now()-interval '2 minutes' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if err := request.StartGuestAccess(ctx, folio, buyerEmail); err != nil || challenge.calls != 3 {
		t.Fatalf("suppressed guest mailbox was emailed again: calls=%d err=%v", challenge.calls, err)
	}
	if processed, err := guestDispatcher.ProcessOne(ctx); err != nil || processed {
		t.Fatalf("suppressed mailbox queued more work: %v", err)
	}
}

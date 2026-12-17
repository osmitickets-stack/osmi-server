package services

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
)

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
	var syntheticAdminID int64
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if requestID != 0 {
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
	if _, _, err := request.Submit(ctx, order.PublicID, proof, []string{issued[0].PublicID}, "voluntary"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("second live request for same ticket accepted: %v", err)
	}
	if err := request.Approve(ctx, folio, "osmi"); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("guest approved their own refund: %v", err)
	}
	var adminPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash,is_active,is_superuser)
		VALUES ($1,'synthetic-test-only',true,true) RETURNING id,public_uuid::text`,
		fmt.Sprintf("a5-refund-admin-%d@example.invalid", time.Now().UnixNano())).Scan(&syntheticAdminID, &adminPublicID); err != nil {
		t.Fatal(err)
	}
	adminCtx := osmicontext.WithUserID(ctx, adminPublicID)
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
	if _, err := pool.Exec(ctx, `UPDATE auth.users SET is_active=false WHERE id=$1`, syntheticAdminID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := request.BeginProcessing(adminCtx, folio); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("inactive administrator retried refund processing: %v", err)
	}
}

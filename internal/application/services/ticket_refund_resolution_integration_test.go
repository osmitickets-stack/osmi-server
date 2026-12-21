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

func TestResolveExternalRefundRequiresProviderSuccessAndExactTicketsIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 2)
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
	order, issued, err := createOrder.CreateOrder(ctx, &orderdto.CreateOrderRequest{
		CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
		CustomerEmail: fmt.Sprintf("a5-external-refund-%d@example.invalid", time.Now().UnixNano()),
		Items:         []orderdto.CreateOrderItemRequest{{TicketTypeID: typePublicID, Quantity: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(issued) != 2 {
		t.Fatal("expected two synthetic tickets")
	}
	var adminID, refundID int64
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, q := range []string{
			`DELETE FROM billing.refund_ticket_allocations WHERE refund_id=$1`,
			`DELETE FROM billing.refund_review_cases WHERE refund_id=$1`,
			`DELETE FROM billing.refunds WHERE id=$1`,
		} {
			if refundID != 0 {
				if _, err := pool.Exec(cleanup, q, refundID); err != nil {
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
		if adminID != 0 {
			if _, err := pool.Exec(cleanup, `DELETE FROM auth.users WHERE id=$1`, adminID); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET status='sold',sold_at=now() WHERE order_id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.ticket_types SET reserved_quantity=0,sold_quantity=2 WHERE id=$1`, typeID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='completed',payment_status='partially_refunded' WHERE id=$1`, order.ID); err != nil {
		t.Fatal(err)
	}
	intent := fmt.Sprintf("pi_a5_external_%d", order.ID)
	providerRefundID := fmt.Sprintf("re_a5_external_resolution_%d", order.ID)
	var paymentID int64
	if err := pool.QueryRow(ctx, `INSERT INTO billing.payments(order_id,provider_id,provider_transaction_id,amount,currency,status)
		VALUES ($1,$2,$3,20,'MXN','partially_refunded') RETURNING id`, order.ID, providerID, intent).Scan(&paymentID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO billing.refunds(payment_id,order_id,refund_amount,currency,status,provider_refund_id,reconciliation_status)
		VALUES ($1,$2,10,'MXN','succeeded',$3,'review_required') RETURNING id`, paymentID, order.ID, providerRefundID).Scan(&refundID); err != nil {
		t.Fatal(err)
	}
	var adminPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash,is_active,is_superuser)
		VALUES ($1,'synthetic-test-only',true,true) RETURNING id,public_uuid::text`,
		fmt.Sprintf("a5-external-admin-%d@example.invalid", time.Now().UnixNano())).Scan(&adminID, &adminPublicID); err != nil {
		t.Fatal(err)
	}
	request := NewTicketRefundRequestService(tickets, NewBuyerAuthorizationService(postgres.NewUserRepository(pool), customers))
	inspector := &isolatedRefundProvider{result: repository.StripeRefund{
		ID: providerRefundID, PaymentIntentID: intent, AmountMinor: 1000, Currency: "MXN", Status: "succeeded",
	}}
	request.SetExecutionProvider(inspector, postgres.NewPaymentRepository(pool))
	adminCtx := osmicontext.WithUserID(ctx, adminPublicID)
	const note = "Provider identity and exact ticket reviewed"
	if err := request.ResolveExternalRefund(ctx, providerRefundID, []string{issued[0].PublicID}, note); !errors.Is(err, ErrTicketRefundUnavailable) || inspector.inspectionCalls.Load() != 0 {
		t.Fatalf("anonymous resolution reached provider: %v calls=%d", err, inspector.inspectionCalls.Load())
	}
	inspector.result.Status = "pending"
	if err := request.ResolveExternalRefund(adminCtx, providerRefundID, []string{issued[0].PublicID}, note); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("pending provider refund changed QR: %v", err)
	}
	inspector.result.Status = "succeeded"
	inspector.result.AmountMinor = 999
	if err := request.ResolveExternalRefund(adminCtx, providerRefundID, []string{issued[0].PublicID}, note); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("provider amount mismatch was accepted: %v", err)
	}
	inspector.result.AmountMinor = 1000
	if err := request.ResolveExternalRefund(adminCtx, providerRefundID, []string{uuid.NewString()}, note); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("unknown ticket was accepted: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET transferred_at=now() WHERE id=$1`, issued[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := request.ResolveExternalRefund(adminCtx, providerRefundID, []string{issued[0].PublicID}, note); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("transferred ticket was revoked: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET transferred_at=NULL WHERE id=$1`, issued[0].ID); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- request.ResolveExternalRefund(adminCtx, providerRefundID, []string{issued[0].PublicID}, note)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for result := range results {
		if result == nil {
			successes++
		} else if !errors.Is(result, ErrTicketRefundUnavailable) {
			t.Fatalf("concurrent resolution failed unexpectedly: %v", result)
		}
	}
	if successes != 1 {
		t.Fatalf("expected one confirmed resolution, got %d", successes)
	}
	var ticketStatus, reconciliationStatus string
	var allocationCount int
	if err := pool.QueryRow(ctx, `SELECT t.status::text,r.reconciliation_status,
		(SELECT count(*) FROM billing.refund_ticket_allocations a WHERE a.refund_id=r.id AND a.ticket_id=t.id AND a.reviewed_by=$2)
		FROM ticketing.tickets t JOIN billing.refunds r ON r.order_id=t.order_id WHERE t.id=$1`, issued[0].ID, adminID).
		Scan(&ticketStatus, &reconciliationStatus, &allocationCount); err != nil {
		t.Fatal(err)
	}
	if ticketStatus != "refunded" || reconciliationStatus != "reconciled" || allocationCount != 1 {
		t.Fatalf("manual resolution missing selective ticket/audit: %s|%s|%d", ticketStatus, reconciliationStatus, allocationCount)
	}
	var untouchedStatus, finalOrderStatus string
	if err := pool.QueryRow(ctx, `SELECT status::text FROM ticketing.tickets WHERE id=$1`, issued[1].ID).Scan(&untouchedStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status::text FROM billing.orders WHERE id=$1`, order.ID).Scan(&finalOrderStatus); err != nil {
		t.Fatal(err)
	}
	if untouchedStatus != "sold" || finalOrderStatus != "completed" {
		t.Fatalf("unselected ticket/order changed: %s|%s", untouchedStatus, finalOrderStatus)
	}
	checkTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tickets.CheckInTx(ctx, checkTx, issued[0].ID, time.Now(), "qr_code", "isolated", nil); !errors.Is(err, repository.ErrTicketNotAvailable) {
		t.Fatalf("refunded ticket admitted check-in: %v", err)
	}
	if err := checkTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	checkTx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tickets.CheckInTx(ctx, checkTx, issued[1].ID, time.Now(), "qr_code", "isolated", nil); err != nil {
		t.Fatalf("unaffected ticket lost check-in eligibility: %v", err)
	}
	if err := checkTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := request.ResolveExternalRefund(adminCtx, providerRefundID, []string{issued[0].PublicID}, note); !errors.Is(err, ErrTicketRefundUnavailable) {
		t.Fatalf("repeated resolution modified a settled refund: %v", err)
	}
}

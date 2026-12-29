package services

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
)

func TestCheckoutAttemptConcurrentReplayIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 2)
	var publicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	email := fmt.Sprintf("a5-attempt-%d@example.invalid", typeID)
	var recoveryProviderID int16
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.payments WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.ticket_price_snapshots WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM ticketing.tickets WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.order_items WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.orders WHERE customer_email=$1`, email)
		if recoveryProviderID != 0 {
			_, _ = pool.Exec(cleanup, `DELETE FROM billing.payment_providers WHERE id=$1`, recoveryProviderID)
		}
	})
	_, signer := newCheckInTestService(t)
	service := NewOrderService(postgres.NewOrderRepository(pool), postgres.NewCustomerRepository(pool),
		postgres.NewTicketTypeRepository(pool), postgres.NewTicketRepository(pool), signer)
	attemptID, proof := testCheckoutAttemptID(), testCheckoutProof()
	recoveryKey := testCheckoutProof()
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, testCheckoutAttemptID(), recoveryKey); err != nil || safe {
		t.Fatalf("missing order was released despite possible in-flight creation: safe=%v err=%v", safe, err)
	}
	req := &orderdto.CreateOrderRequest{
		CheckoutAttemptID: attemptID, CheckoutProof: proof, CheckoutRecoveryKey: recoveryKey, CustomerEmail: email,
		CustomerName: "Synthetic Guest", Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: publicID, Quantity: 1}},
	}
	type result struct {
		id, proof string
		tickets   int
		err       error
	}
	results := make(chan result, 8)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			order, tickets, err := service.CreateOrder(ctx, req)
			if err != nil {
				results <- result{err: err}
				return
			}
			results <- result{id: order.PublicID, proof: order.CheckoutProof, tickets: len(tickets)}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var firstID string
	for r := range results {
		if r.err != nil || r.proof != proof || r.tickets != 1 || (firstID != "" && firstID != r.id) {
			t.Fatalf("concurrent attempt replay differed: %+v", r)
		}
		firstID = r.id
	}
	check := func(wantOrders, wantTickets, wantReserved int) {
		t.Helper()
		var orders, tickets, reserved int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM billing.orders WHERE customer_email=$1),
			(SELECT count(*) FROM ticketing.tickets WHERE ticket_type_id=$2),
			(SELECT reserved_quantity FROM ticketing.ticket_types WHERE id=$2)`, email, typeID).Scan(&orders, &tickets, &reserved); err != nil {
			t.Fatal(err)
		}
		if orders != wantOrders || tickets != wantTickets || reserved != wantReserved {
			t.Fatalf("orders/tickets/reserved=%d/%d/%d, want %d/%d/%d", orders, tickets, reserved, wantOrders, wantTickets, wantReserved)
		}
	}
	check(1, 1, 1)
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || safe {
		t.Fatalf("live reservation was releasable: safe=%v err=%v", safe, err)
	}
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, testCheckoutProof()); err != nil || safe {
		t.Fatalf("wrong recovery key was accepted: safe=%v err=%v", safe, err)
	}
	wrong := *req
	wrong.CheckoutProof = testCheckoutProof()
	if _, _, err := service.CreateOrder(ctx, &wrong); err == nil {
		t.Fatal("same attempt accepted a different proof")
	}
	wrong = *req
	wrong.CustomerName = "Different Buyer"
	if _, _, err := service.CreateOrder(ctx, &wrong); err == nil {
		t.Fatal("same attempt accepted a different request")
	}
	check(1, 1, 1)
	newPurchase := *req
	newPurchase.CheckoutAttemptID, newPurchase.CheckoutProof = testCheckoutAttemptID(), testCheckoutProof()
	second, _, err := service.CreateOrder(ctx, &newPurchase)
	if err != nil || second.PublicID == firstID {
		t.Fatalf("deliberate new purchase failed: %v", err)
	}
	check(2, 2, 2)
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='completed',payment_status='paid' WHERE public_uuid=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || !safe {
		t.Fatalf("verified paid order was not releasable: safe=%v err=%v", safe, err)
	}
	if _, _, err := service.CreateOrder(ctx, req); err == nil {
		t.Fatal("paid attempt was replayed")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='pending',payment_status='failed' WHERE public_uuid=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CreateOrder(ctx, req); err == nil {
		t.Fatal("failed attempt was replayed")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='expired',payment_status='pending' WHERE public_uuid=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CreateOrder(ctx, req); err == nil {
		t.Fatal("expired attempt was replayed")
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.orders SET status='pending',payment_status='pending' WHERE public_uuid=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET reservation_expires_at=NOW()-INTERVAL '1 second' WHERE order_id=(SELECT id FROM billing.orders WHERE public_uuid=$1)`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CreateOrder(ctx, req); err == nil {
		t.Fatal("attempt with expired reservation was replayed")
	}
	check(2, 2, 2)
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || safe {
		t.Fatalf("expired timestamp alone released a reservation: safe=%v err=%v", safe, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET status='expired',reservation_expires_at=NULL WHERE order_id=(SELECT id FROM billing.orders WHERE public_uuid=$1)`, firstID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.ticket_types SET reserved_quantity=reserved_quantity-1 WHERE id=$1 AND reserved_quantity>0`, typeID); err != nil {
		t.Fatal(err)
	}
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || safe {
		t.Fatalf("expired order without provider proof was released: safe=%v err=%v", safe, err)
	}
	providerCode := "rcv" + attemptID[:14]
	if err := pool.QueryRow(ctx, `INSERT INTO billing.payment_providers(code,name) VALUES ($1,'A5 isolated recovery fixture') RETURNING id`, providerCode).Scan(&recoveryProviderID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO billing.payments(order_id,provider_id,provider_transaction_id,amount,currency,status,payment_method)
		VALUES ((SELECT id FROM billing.orders WHERE public_uuid=$1),$2,$3,10,'MXN','processing','card')`, firstID, recoveryProviderID, "pi_a5_recovery_"+attemptID); err != nil {
		t.Fatal(err)
	}
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || safe {
		t.Fatalf("active provider intent was released: safe=%v err=%v", safe, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE billing.payments SET status='failed',cancelled_at=NOW() WHERE provider_transaction_id=$1`, "pi_a5_recovery_"+attemptID); err != nil {
		t.Fatal(err)
	}
	if safe, err := service.CheckCheckoutAttemptRelease(ctx, attemptID, recoveryKey); err != nil || !safe {
		t.Fatalf("fully expired order with confirmed cancellation was not releasable: safe=%v err=%v", safe, err)
	}
}

func TestCheckoutAttemptUniqueIndexIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	key := testCheckoutAttemptID()
	insert := `INSERT INTO billing.orders(customer_email,subtotal,total_amount,currency,metadata)
		VALUES ('a5-index@example.invalid',0,0,'MXN',jsonb_build_object('checkout_attempt_id',$1::text))`
	if _, err := tx.Exec(ctx, insert, key); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, insert, key)
	pgErr, ok := err.(*pgconn.PgError)
	if !ok || pgErr.Code != "23505" || pgErr.ConstraintName != "orders_checkout_attempt_id_key" {
		t.Fatalf("database did not enforce unique attempt: %v", err)
	}
}

func TestCheckoutAttemptRejectsPartialReservationIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 2)
	var publicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	email := fmt.Sprintf("a5-partial-%d@example.invalid", typeID)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.ticket_price_snapshots WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM ticketing.tickets WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.order_items WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email=$1)`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.orders WHERE customer_email=$1`, email)
	})
	_, signer := newCheckInTestService(t)
	service := NewOrderService(postgres.NewOrderRepository(pool), postgres.NewCustomerRepository(pool),
		postgres.NewTicketTypeRepository(pool), postgres.NewTicketRepository(pool), signer)
	req := &orderdto.CreateOrderRequest{
		CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(), CustomerEmail: email,
		CustomerName: "Synthetic Guest", Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: publicID, Quantity: 2}},
	}
	order, tickets, err := service.CreateOrder(ctx, req)
	if err != nil || len(tickets) != 2 {
		t.Fatalf("create two-ticket reservation: %v, tickets=%d", err, len(tickets))
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET reservation_expires_at=NOW()-INTERVAL '1 second' WHERE public_uuid=$1`, tickets[0].PublicID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CreateOrder(ctx, req); err == nil {
		t.Fatal("partial reservation was replayed")
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM billing.orders WHERE public_uuid=$1`, order.PublicID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replay changed order count: %d, %v", count, err)
	}
}

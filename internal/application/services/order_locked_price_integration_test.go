package services

import (
	"context"
	"fmt"
	"testing"
	"time"

	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
)

// staleTicketTypeLookup simulates an organizer changing the price after the
// public lookup but before the checkout transaction locks inventory.
type staleTicketTypeLookup struct {
	repository.TicketTypeRepository
	stale *entities.TicketType
}

func (r staleTicketTypeLookup) FindByPublicID(context.Context, string) (*entities.TicketType, error) {
	return r.stale, nil
}

func TestOrderChargesLockedPriceIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 1)
	realTypes := postgres.NewTicketTypeRepository(pool)
	var publicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	stale, err := realTypes.FindByPublicID(ctx, publicID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ticketing.ticket_types SET base_price=25 WHERE id=$1`, typeID); err != nil {
		t.Fatal(err)
	}
	_, signer := newCheckInTestService(t)
	service := NewOrderService(postgres.NewOrderRepository(pool), postgres.NewCustomerRepository(pool),
		staleTicketTypeLookup{TicketTypeRepository: realTypes, stale: stale}, postgres.NewTicketRepository(pool), signer)
	email := fmt.Sprintf("locked-price-%d@example.invalid", time.Now().UnixNano())
	order, tickets, err := service.CreateOrder(ctx, &orderdto.CreateOrderRequest{
		CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
		CustomerEmail: email, Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: publicID, Quantity: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.ticket_price_snapshots WHERE order_id=$1`, order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM ticketing.tickets WHERE order_id=$1`, order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.order_items WHERE order_id=$1`, order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.orders WHERE id=$1`, order.ID)
	})
	if stale.BasePrice != 10 || order.TotalAmount != 25 || len(tickets) != 1 || tickets[0].FinalPrice != 25 {
		t.Fatalf("checkout used stale price: lookup=%v order=%v tickets=%d", stale.BasePrice, order.TotalAmount, len(tickets))
	}
	var itemPrice float64
	if err := pool.QueryRow(ctx, `SELECT unit_price FROM billing.order_items WHERE order_id=$1`, order.ID).Scan(&itemPrice); err != nil || itemPrice != 25 {
		t.Fatalf("persisted item price differs from locked price: %v, %v", itemPrice, err)
	}
	var ticketMinor, orderMinor int64
	var policy string
	if err := pool.QueryRow(ctx, `SELECT s.paid_minor,round(o.total_amount*100)::bigint,s.policy_version
		FROM billing.ticket_price_snapshots s JOIN billing.orders o ON o.id=s.order_id
		WHERE s.ticket_id=$1`, tickets[0].ID).Scan(&ticketMinor, &orderMinor, &policy); err != nil {
		t.Fatal(err)
	}
	if ticketMinor != 2500 || orderMinor != ticketMinor || policy != "checkout-zero-fees-v1" {
		t.Fatalf("ticket price snapshot mismatch: ticket=%d order=%d policy=%s", ticketMinor, orderMinor, policy)
	}
}

func TestConcurrentPriceEditUsesCommittedLockedPriceIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 1)
	var publicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	_, signer := newCheckInTestService(t)
	service := NewOrderService(postgres.NewOrderRepository(pool), postgres.NewCustomerRepository(pool),
		postgres.NewTicketTypeRepository(pool), postgres.NewTicketRepository(pool), signer)

	// The organizer has changed the price but has not committed. A normal
	// lookup sees 10 while the reservation must wait for this row lock.
	priceEdit, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer priceEdit.Rollback(ctx)
	if _, err := priceEdit.Exec(ctx, `UPDATE ticketing.ticket_types SET base_price=25 WHERE id=$1`, typeID); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		order   *entities.Order
		tickets []*entities.Ticket
		err     error
	}
	result := make(chan outcome, 1)
	email := fmt.Sprintf("concurrent-price-%d@example.invalid", time.Now().UnixNano())
	go func() {
		order, tickets, err := service.CreateOrder(ctx, &orderdto.CreateOrderRequest{
			CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
			CustomerEmail: email, Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: publicID, Quantity: 1}},
		})
		result <- outcome{order, tickets, err}
	}()

	// Observe actual lock contention, rather than relying on a sleep or a
	// fabricated stale repository result.
	deadline := time.Now().Add(8 * time.Second)
	blocked := false
	for time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type='Lock'
			  AND query LIKE '%FOR UPDATE OF tt FOR SHARE OF e%'
		`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			blocked = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("checkout did not wait for the concurrent price edit")
	}
	if err := priceEdit.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	completed := <-result
	if completed.err != nil {
		t.Fatal(completed.err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.ticket_price_snapshots WHERE order_id=$1`, completed.order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM ticketing.tickets WHERE order_id=$1`, completed.order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.order_items WHERE order_id=$1`, completed.order.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.orders WHERE id=$1`, completed.order.ID)
	})
	if completed.order.TotalAmount != 25 || len(completed.tickets) != 1 || completed.tickets[0].FinalPrice != 25 {
		t.Fatalf("concurrent price edit produced inconsistent order: total=%v tickets=%d", completed.order.TotalAmount, len(completed.tickets))
	}
	var storedPrice float64
	if err := pool.QueryRow(ctx, `SELECT unit_price FROM billing.order_items WHERE order_id=$1`, completed.order.ID).Scan(&storedPrice); err != nil || storedPrice != 25 {
		t.Fatalf("concurrent order line price mismatch: price=%v err=%v", storedPrice, err)
	}
}

func TestDuplicateTicketTypeCannotBypassPerOrderLimitIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 10)
	var publicID string
	if err := pool.QueryRow(ctx, `UPDATE ticketing.ticket_types SET max_per_order=1 WHERE id=$1 RETURNING public_uuid::text`, typeID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	_, signer := newCheckInTestService(t)
	service := NewOrderService(postgres.NewOrderRepository(pool), postgres.NewCustomerRepository(pool),
		postgres.NewTicketTypeRepository(pool), postgres.NewTicketRepository(pool), signer)
	email := fmt.Sprintf("duplicate-lines-%d@example.invalid", time.Now().UnixNano())
	if _, _, err := service.CreateOrder(ctx, &orderdto.CreateOrderRequest{
		CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
		CustomerEmail: email,
		Items: []orderdto.CreateOrderItemRequest{
			{TicketTypeID: publicID, Quantity: 1}, {TicketTypeID: publicID, Quantity: 1},
		},
	}); err == nil {
		t.Fatal("duplicate ticket type bypassed per-order limit")
	}
	var reserved, orders int
	if err := pool.QueryRow(ctx, `SELECT reserved_quantity FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM billing.orders WHERE customer_email=$1`, email).Scan(&orders); err != nil {
		t.Fatal(err)
	}
	if reserved != 0 || orders != 0 {
		t.Fatalf("rejected order left reservations or order rows: reserved=%d orders=%d", reserved, orders)
	}
}

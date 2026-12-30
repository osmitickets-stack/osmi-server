package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	paymentdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/payment"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/stripe/stripe-go/v83"
)

type organizerCheckoutProvider struct {
	intent         *stripe.PaymentIntent
	creates, reads int
}

func (p *organizerCheckoutProvider) CreatePaymentIntent(int64, string, string, int) (*stripe.PaymentIntent, error) {
	p.creates++
	return p.intent, nil
}

func (p *organizerCheckoutProvider) GetPaymentIntent(string) (*stripe.PaymentIntent, error) {
	p.reads++
	return p.intent, nil
}

func TestCheckoutStopsWhenPublishedEventOrganizerIsInactive(t *testing.T) {
	pool := requireIntegrationDB(t)
	ensureStripeTestProvider(t, pool)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	typeID := concurrencyTicketType(t, pool, 5)
	otherTypeID := concurrencyTicketType(t, pool, 5)
	var organizerID int64
	var publicTypeID, publicOtherTypeID string
	if err := pool.QueryRow(ctx, `SELECT e.organizer_id, a.public_uuid::text, b.public_uuid::text
		FROM ticketing.ticket_types a JOIN ticketing.events e ON e.id = a.event_id
		CROSS JOIN ticketing.ticket_types b WHERE a.id = $1 AND b.id = $2`,
		typeID, otherTypeID).Scan(&organizerID, &publicTypeID, &publicOtherTypeID); err != nil {
		t.Fatal(err)
	}
	email := fmt.Sprintf("a5rf-organizer-%d@example.invalid", typeID)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, query := range []string{
			`DELETE FROM billing.payments WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email = $1)`,
			`DELETE FROM billing.ticket_price_snapshots WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email = $1)`,
			`DELETE FROM ticketing.tickets WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email = $1)`,
			`DELETE FROM billing.order_items WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email = $1)`,
			`DELETE FROM billing.orders WHERE customer_email = $1`,
		} {
			if _, err := pool.Exec(cleanup, query, email); err != nil {
				t.Errorf("clean isolated organizer checkout: %v", err)
			}
		}
	})

	_, signer := newCheckInTestService(t)
	orderRepo := postgres.NewOrderRepository(pool)
	ticketRepo := postgres.NewTicketRepository(pool)
	ticketTypes := postgres.NewTicketTypeRepository(pool)
	orders := NewOrderService(orderRepo, postgres.NewCustomerRepository(pool), ticketTypes, ticketRepo, signer)
	provider := &organizerCheckoutProvider{intent: &stripe.PaymentIntent{
		ID: fmt.Sprintf("pi_a5rf_organizer_%d", typeID), ClientSecret: "synthetic_client_secret",
		Amount: 1000, Currency: stripe.CurrencyMXN, Status: stripe.PaymentIntentStatusRequiresPaymentMethod,
	}}
	payments := NewPaymentService(postgres.NewPaymentRepository(pool), orderRepo, ticketRepo, ticketTypes,
		nil, provider, "", nil)
	request := func(ids ...string) *orderdto.CreateOrderRequest {
		req := &orderdto.CreateOrderRequest{
			CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
			CheckoutRecoveryKey: testCheckoutProof(), CustomerEmail: email, CustomerName: "Synthetic Buyer",
		}
		for _, id := range ids {
			req.Items = append(req.Items, orderdto.CreateOrderItemRequest{TicketTypeID: id, Quantity: 1})
		}
		return req
	}
	firstRequest := request(publicTypeID)
	first, firstTickets, err := orders.CreateOrder(ctx, firstRequest)
	if err != nil || first == nil || len(firstTickets) != 1 {
		t.Fatalf("active organizer checkout failed: %v", err)
	}
	mixed, mixedTickets, err := orders.CreateOrder(ctx, request(publicTypeID, publicOtherTypeID))
	if err != nil || mixed == nil || len(mixedTickets) != 2 {
		t.Fatalf("active mixed checkout failed: %v", err)
	}
	firstIntent := &paymentdto.CreatePaymentIntentRequest{OrderID: first.PublicID, Currency: "MXN"}
	intent, err := payments.CreatePaymentIntent(ctx, firstIntent)
	if err != nil || intent == nil || intent.PaymentIntentID != provider.intent.ID {
		t.Fatalf("initial simulated payment failed: %v", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE ticketing.organizers SET is_active = false WHERE id = $1`, organizerID); err != nil {
		t.Fatal(err)
	}
	if order, tickets, err := orders.CreateOrder(ctx, request(publicTypeID)); err == nil || order != nil || len(tickets) != 0 {
		t.Fatalf("new checkout for published event with inactive organizer was not blocked: %v", err)
	}
	if order, tickets, err := orders.CreateOrder(ctx, firstRequest); !errors.Is(err, errCheckoutOrganizerUnavailable) || order != nil || len(tickets) != 0 {
		t.Fatalf("checkout replay was not blocked: %v", err)
	}
	if got, err := payments.CreatePaymentIntent(ctx, firstIntent); !errors.Is(err, errCheckoutOrganizerUnavailable) || got != nil {
		t.Fatalf("previous payment intent was returned after deactivation: %v", err)
	}
	if got, err := payments.CreatePaymentIntent(ctx, &paymentdto.CreatePaymentIntentRequest{OrderID: mixed.PublicID, Currency: "MXN"}); !errors.Is(err, errCheckoutOrganizerUnavailable) || got != nil {
		t.Fatalf("payment for a mixed order with an inactive organizer was not blocked: %v", err)
	}
	if provider.creates != 1 || provider.reads != 0 {
		t.Fatalf("unexpected provider calls after deactivation: create=%d read=%d", provider.creates, provider.reads)
	}

	var eventStatus string
	var orderCount, reservations, ticketCount, paymentCount int
	if err := pool.QueryRow(ctx, `SELECT e.status, tt.reserved_quantity,
		(SELECT count(*) FROM billing.orders WHERE customer_email = $2),
		(SELECT count(*) FROM ticketing.tickets WHERE ticket_type_id = $1 AND status = 'reserved'),
		(SELECT count(*) FROM billing.payments WHERE order_id IN
			(SELECT id FROM billing.orders WHERE customer_email = $2) AND status = 'processing')
		FROM ticketing.ticket_types tt JOIN ticketing.events e ON e.id = tt.event_id WHERE tt.id = $1`,
		typeID, email).Scan(&eventStatus, &reservations, &orderCount, &ticketCount, &paymentCount); err != nil {
		t.Fatal(err)
	}
	if eventStatus != "published" || orderCount != 2 || reservations != 2 || ticketCount != 2 || paymentCount != 1 {
		t.Fatalf("deactivation changed the fixture unexpectedly: event=%s orders=%d reserved=%d tickets=%d payments=%d",
			eventStatus, orderCount, reservations, ticketCount, paymentCount)
	}
	if order, tickets, err := orders.CreateOrder(ctx, request(publicOtherTypeID)); err != nil || order == nil || len(tickets) != 1 {
		t.Fatalf("checkout for the unrelated active organizer was affected: %v", err)
	}
}

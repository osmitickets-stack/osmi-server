package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
	postgres "github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"github.com/stripe/stripe-go/v83"
	"github.com/stripe/stripe-go/v83/webhook"
)

type organizerDrainProvider struct {
	t                  *testing.T
	intentID           string
	cancelStatus       stripe.PaymentIntentStatus
	readStatus         stripe.PaymentIntentStatus
	cancelCalls, reads int
}

func (p *organizerDrainProvider) CancelPaymentIntent(id string) (*stripe.PaymentIntent, error) {
	if id != p.intentID {
		p.t.Fatal("worker attempted to cancel a different intent")
	}
	p.cancelCalls++
	if p.cancelStatus == "" {
		return nil, errors.New("simulated cancellation response unavailable")
	}
	return &stripe.PaymentIntent{ID: id, Status: p.cancelStatus}, nil
}

func (p *organizerDrainProvider) GetPaymentIntent(id string) (*stripe.PaymentIntent, error) {
	if id != p.intentID {
		p.t.Fatal("worker attempted to read a different intent")
	}
	p.reads++
	if p.readStatus == "" {
		return nil, errors.New("simulated provider status unavailable")
	}
	return &stripe.PaymentIntent{ID: id, Status: p.readStatus}, nil
}

type drainState struct {
	orderStatus, orderPaymentStatus, paymentStatus, ticketStatus string
	canceled, hasQR                                              bool
	reserved, sold, emailJobs                                    int
}

func assertDrainState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orderID, typeID int64, want drainState) {
	t.Helper()
	var got drainState
	if err := pool.QueryRow(ctx, `
		SELECT o.status, o.payment_status, p.status, t.status, p.cancelled_at IS NOT NULL,
		       COALESCE(t.qr_code_data, '') <> '', tt.reserved_quantity, tt.sold_quantity,
		       (SELECT count(*) FROM notifications.ticket_email_jobs WHERE order_id = o.id)
		FROM billing.orders o JOIN billing.payments p ON p.order_id = o.id
		JOIN ticketing.tickets t ON t.order_id = o.id
		JOIN ticketing.ticket_types tt ON tt.id = t.ticket_type_id
		WHERE o.id = $1 AND tt.id = $2`, orderID, typeID).Scan(
		&got.orderStatus, &got.orderPaymentStatus, &got.paymentStatus, &got.ticketStatus,
		&got.canceled, &got.hasQR, &got.reserved, &got.sold, &got.emailJobs,
	); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("drain changed payment, inventory or fulfillment unexpectedly: got %+v, want %+v", got, want)
	}
}

func TestWorkerDrainsPreviouslyIssuedIntentsAfterOrganizerDeactivation(t *testing.T) {
	pool := workerTestDB(t)
	held := drainState{orderStatus: "pending", orderPaymentStatus: "pending", paymentStatus: "processing", ticketStatus: "reserved", reserved: 1}
	expired := drainState{orderStatus: "pending", orderPaymentStatus: "pending", paymentStatus: "failed", ticketStatus: "expired", canceled: true}
	fulfilled := drainState{orderStatus: "completed", orderPaymentStatus: "paid", paymentStatus: "completed", ticketStatus: "sold", hasQR: true, sold: 1, emailJobs: 1}

	for _, scenario := range []string{"confirmed_cancellation", "unknown_then_already_canceled", "processing", "payment_succeeded"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			orderID, typeID, _, intentID := workerFixture(t, pool)
			if _, err := pool.Exec(ctx, `UPDATE ticketing.events SET status='published', visibility='public'
				WHERE id=(SELECT event_id FROM ticketing.ticket_types WHERE id=$1)`, typeID); err != nil {
				t.Fatal(err)
			}
			// The locally persisted intent already exists. A separate organizer
			// change must leave both the published event and the open intent intact.
			if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET reservation_expires_at=NOW()+INTERVAL '5 minutes' WHERE order_id=$1`, orderID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE ticketing.organizers SET is_active=false WHERE id=(
				SELECT e.organizer_id FROM ticketing.events e JOIN ticketing.ticket_types tt ON tt.event_id=e.id WHERE tt.id=$1)`, typeID); err != nil {
				t.Fatal(err)
			}
			provider := &organizerDrainProvider{t: t, intentID: intentID}
			repo := postgres.NewTicketTypeRepository(pool)
			cycle := func(wantCanceled int, wantReleased int64) {
				t.Helper()
				canceled, err := reconcileExpiredIntents(ctx, pool, provider)
				if err != nil || canceled != wantCanceled {
					t.Fatalf("worker cancellation count=%d, want %d, error=%v", canceled, wantCanceled, err)
				}
				released, err := repo.ReleaseExpiredReservations(ctx)
				if err != nil || released != wantReleased {
					t.Fatalf("worker released %d tickets, want %d, error=%v", released, wantReleased, err)
				}
			}
			cycle(0, 0)
			assertDrainState(t, ctx, pool, orderID, typeID, held)
			if provider.cancelCalls != 0 || provider.reads != 0 {
				t.Fatal("worker called the provider before the reservation expired")
			}
			if _, err := pool.Exec(ctx, `UPDATE ticketing.tickets SET reservation_expires_at=NOW()-INTERVAL '1 second' WHERE order_id=$1`, orderID); err != nil {
				t.Fatal(err)
			}

			switch scenario {
			case "confirmed_cancellation":
				provider.cancelStatus = stripe.PaymentIntentStatusCanceled
				cycle(1, 1)
				assertDrainState(t, ctx, pool, orderID, typeID, expired)
			case "unknown_then_already_canceled":
				cycle(0, 0)
				assertDrainState(t, ctx, pool, orderID, typeID, held)
				if provider.cancelCalls != 1 || provider.reads != 1 {
					t.Fatal("worker did not check the provider after an uncertain cancellation")
				}
				provider.readStatus = stripe.PaymentIntentStatusCanceled
				cycle(1, 1)
				assertDrainState(t, ctx, pool, orderID, typeID, expired)
			case "processing":
				provider.readStatus = stripe.PaymentIntentStatusProcessing
				cycle(0, 0)
				assertDrainState(t, ctx, pool, orderID, typeID, held)
				return
			case "payment_succeeded":
				provider.readStatus = stripe.PaymentIntentStatusSucceeded
				cycle(0, 0)
				assertDrainState(t, ctx, pool, orderID, typeID, held)
				confirmDrainPayment(t, ctx, pool, orderID, typeID, intentID)
				assertDrainState(t, ctx, pool, orderID, typeID, fulfilled)
			}
			calls, reads := provider.cancelCalls, provider.reads
			cycle(0, 0)
			if provider.cancelCalls != calls || provider.reads != reads {
				t.Fatal("worker revisited an already resolved intent")
			}
		})
	}
}

func confirmDrainPayment(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orderID, typeID int64, intentID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO billing.order_items(order_id, ticket_type_id, quantity, unit_price, total_price, base_price)
		VALUES ($1, $2, 1, 10, 10, 10)`, orderID, typeID); err != nil {
		t.Fatal(err)
	}
	var orderPublicID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM billing.orders WHERE id=$1`, orderID).Scan(&orderPublicID); err != nil {
		t.Fatal(err)
	}
	const secret = "test-only-organizer-drain"
	eventID := "evt_" + intentID
	payload, err := json.Marshal(map[string]any{
		"id": eventID, "type": "payment_intent.succeeded", "object": "event", "api_version": "2026-04-22.dahlia",
		"data": map[string]any{"object": map[string]any{
			"id": intentID, "object": "payment_intent", "status": "succeeded",
			"currency": "mxn", "amount": 1000, "amount_received": 1000,
			"metadata": map[string]string{"order_id": orderPublicID},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, `DELETE FROM audit.stripe_events WHERE event_id = $1`, eventID); err != nil {
			t.Errorf("remove simulated event: %v", err)
		}
	})
	signer, err := security.NewTicketCredentialService("drain-test", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	service := services.NewPaymentService(postgres.NewPaymentRepository(pool), postgres.NewOrderRepository(pool),
		postgres.NewTicketRepository(pool), postgres.NewTicketTypeRepository(pool), nil, nil, secret, nil, signer)
	service.SetTicketEmailOutbox(email.NewTicketEmailOutbox(pool))
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: secret})
	for range 2 {
		if err := service.HandleWebhook(ctx, signed.Payload, signed.Header); err != nil {
			t.Fatalf("signed synthetic success webhook failed: %v", err)
		}
	}
}

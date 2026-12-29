package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
	postgres "github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

func testStripeSignature(payload []byte, secret string, timestamp int64) string {
	signedPayload := fmt.Sprintf("%d.%s", timestamp, payload)

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signedPayload))

	return fmt.Sprintf(
		"t=%d,v1=%s",
		timestamp,
		hex.EncodeToString(mac.Sum(nil)),
	)
}

func TestHandleWebhookConcurrentSameEventIsIdempotent(t *testing.T) {
	pool := requireIntegrationDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	paymentRepo := postgres.NewPaymentRepository(pool)
	orderRepo := postgres.NewOrderRepository(pool)
	ticketRepo := postgres.NewTicketRepository(pool)
	ticketTypeRepo := postgres.NewTicketTypeRepository(pool)

	const webhookSecret = "whsec_integration_test_only"
	signer, signerErr := security.NewTicketCredentialService("test-k1", []byte("0123456789abcdef0123456789abcdef"))
	if signerErr != nil {
		t.Fatal(signerErr)
	}

	service := NewPaymentService(
		paymentRepo,
		orderRepo,
		ticketRepo,
		ticketTypeRepo,
		nil,
		nil,
		webhookSecret,
		nil,
		signer,
	)

	service.SetTicketEmailOutbox(email.NewTicketEmailOutbox(pool))
	service.SetRefundReconciliationEnabled(true) // isolated test only

	suffix := time.Now().UnixNano()

	organizerSlug := fmt.Sprintf("wh-org-%d", suffix)
	eventSlug := fmt.Sprintf("wh-event-%d", suffix)
	ticketCode := fmt.Sprintf("WH-%d", suffix)
	paymentIntentID := fmt.Sprintf("pi_integration_%d", suffix)
	stripeEventID := fmt.Sprintf("evt_integration_%d", suffix)

	// --------------------------------------------------------
	// ORGANIZER
	// --------------------------------------------------------

	var organizerID int64

	err := pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.organizers (
			name,
			slug,
			contact_email
		)
		VALUES ($1, $2, $3)
		RETURNING id
		`,
		"Webhook Integration Organizer",
		organizerSlug,
		"integration@example.com",
	).Scan(&organizerID)
	if err != nil {
		t.Fatalf("create organizer: %v", err)
	}

	// --------------------------------------------------------
	// EVENT
	// --------------------------------------------------------

	var eventID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.events (
			organizer_id,
			slug,
			name,
			starts_at,
			ends_at
		)
		VALUES (
			$1,
			$2,
			$3,
			NOW() + INTERVAL '1 day',
			NOW() + INTERVAL '1 day 2 hours'
		)
		RETURNING id
		`,
		organizerID,
		eventSlug,
		"Webhook Concurrency Event",
	).Scan(&eventID)
	if err != nil {
		t.Fatalf("create event: %v", err)
	}

	// --------------------------------------------------------
	// TICKET TYPE
	// --------------------------------------------------------

	var ticketTypeID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.ticket_types (
			event_id,
			name,
			base_price,
			currency,
			total_quantity,
			reserved_quantity,
			sold_quantity
		)
		VALUES ($1, $2, 10.00, 'MXN', 1, 1, 0)
		RETURNING id
		`,
		eventID,
		"Webhook Concurrent Ticket",
	).Scan(&ticketTypeID)
	if err != nil {
		t.Fatalf("create ticket type: %v", err)
	}

	// --------------------------------------------------------
	// ORDER
	// --------------------------------------------------------

	var orderID int64
	var orderPublicID string

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO billing.orders (
			customer_email,
			customer_name,
			subtotal,
			tax_amount,
			service_fee_amount,
			discount_amount,
			total_amount,
			currency,
			status,
			payment_status
		)
		VALUES (
			'integration@example.com',
			'Webhook Buyer',
			10.00,
			0,
			0,
			0,
			10.00,
			'MXN',
			'pending',
			'pending'
		)
		RETURNING id, public_uuid::text
		`,
	).Scan(&orderID, &orderPublicID)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	// --------------------------------------------------------
	// ORDER ITEM
	// --------------------------------------------------------

	_, err = pool.Exec(
		ctx,
		`
		INSERT INTO billing.order_items (
			order_id,
			ticket_type_id,
			quantity,
			unit_price,
			total_price,
			base_price
		)
		VALUES ($1, $2, 1, 10.00, 10.00, 10.00)
		`,
		orderID,
		ticketTypeID,
	)
	if err != nil {
		t.Fatalf("create order item: %v", err)
	}

	// --------------------------------------------------------
	// RESERVED TICKET
	// --------------------------------------------------------

	var ticketID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO ticketing.tickets (
			ticket_type_id,
			event_id,
			order_id,
			code,
			secret_hash,
			status,
			final_price,
			currency,
			reserved_at,
			reservation_expires_at
		)
		VALUES (
			$1,
			$2,
			$3,
			$4,
			'integration-secret',
			'reserved',
			10.00,
			'MXN',
			NOW(),
			NOW() + INTERVAL '5 minutes'
		)
		RETURNING id
		`,
		ticketTypeID,
		eventID,
		orderID,
		ticketCode,
	).Scan(&ticketID)
	if err != nil {
		t.Fatalf("create reserved ticket: %v", err)
	}

	// --------------------------------------------------------
	// PAYMENT PROVIDER
	// --------------------------------------------------------

	var providerID int16

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO billing.payment_providers (
			code,
			name
		)
		VALUES ('iteststripe', 'Integration Stripe')
		ON CONFLICT (code)
		DO UPDATE SET name = EXCLUDED.name
		RETURNING id
		`,
	).Scan(&providerID)
	if err != nil {
		t.Fatalf("create payment provider: %v", err)
	}

	// --------------------------------------------------------
	// PAYMENT
	// --------------------------------------------------------

	var paymentID int64

	err = pool.QueryRow(
		ctx,
		`
		INSERT INTO billing.payments (
			order_id,
			provider_id,
			provider_transaction_id,
			amount,
			currency,
			status,
			payment_method
		)
		VALUES (
			$1,
			$2,
			$3,
			10.00,
			'MXN',
			'processing',
			'card'
		)
		RETURNING id
		`,
		orderID,
		providerID,
		paymentIntentID,
	).Scan(&paymentID)
	if err != nil {
		t.Fatalf("create payment: %v", err)
	}

	// --------------------------------------------------------
	// STRIPE EVENT PAYLOAD
	// --------------------------------------------------------

	payload, err := json.Marshal(map[string]interface{}{
		"id":     stripeEventID,
		"object": "event",
		"type":   "payment_intent.succeeded",
		"data": map[string]interface{}{
			"object": map[string]interface{}{
				"id":     paymentIntentID,
				"object": "payment_intent",
				"metadata": map[string]string{
					"order_id": orderPublicID,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal webhook payload: %v", err)
	}

	signature := testStripeSignature(
		payload,
		webhookSecret,
		time.Now().Unix(),
	)

	// --------------------------------------------------------
	// CLEANUP
	// --------------------------------------------------------

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cleanupCancel()

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM audit.stripe_events WHERE event_id = $1`,
			stripeEventID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM billing.payments WHERE id = $1`,
			paymentID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM ticketing.tickets WHERE id = $1`,
			ticketID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM billing.order_items WHERE order_id = $1`,
			orderID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM billing.orders WHERE id = $1`,
			orderID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM ticketing.ticket_types WHERE id = $1`,
			ticketTypeID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM ticketing.events WHERE id = $1`,
			eventID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM ticketing.organizers WHERE id = $1`,
			organizerID,
		)

		_, _ = pool.Exec(
			cleanupCtx,
			`DELETE FROM billing.payment_providers WHERE id = $1`,
			providerID,
		)
	})

	// --------------------------------------------------------
	// TWO SIMULTANEOUS DELIVERIES OF THE SAME EVENT
	// --------------------------------------------------------
	// A signed but inconsistent event must remain unprocessed for review and
	// must not change the payment or order before the real callback arrives.
	wrongEventID := fmt.Sprintf("evt_wrong_order_%d", suffix)
	wrongPayload, err := json.Marshal(map[string]interface{}{
		"id": wrongEventID, "object": "event", "type": "payment_intent.succeeded",
		"data": map[string]interface{}{"object": map[string]interface{}{
			"id": paymentIntentID, "object": "payment_intent",
			"metadata": map[string]string{"order_id": "00000000-0000-4000-8000-000000000000"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM audit.stripe_events WHERE event_id=$1`, wrongEventID)
	})
	if err := service.HandleWebhook(ctx, wrongPayload, "t=1,v1=invalid"); err == nil {
		t.Fatal("invalid signature accepted")
	}
	if err := service.HandleWebhook(ctx, wrongPayload, testStripeSignature(wrongPayload, webhookSecret, time.Now().Unix())); err == nil {
		t.Fatal("signed event with unrelated order accepted")
	}
	var beforePaymentStatus, beforeOrderPaymentStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM billing.payments WHERE id=$1`, paymentID).Scan(&beforePaymentStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT payment_status FROM billing.orders WHERE id=$1`, orderID).Scan(&beforeOrderPaymentStatus); err != nil {
		t.Fatal(err)
	}
	if beforePaymentStatus != "processing" || beforeOrderPaymentStatus == "paid" {
		t.Fatalf("inconsistent callback changed financial state: payment=%s order=%s", beforePaymentStatus, beforeOrderPaymentStatus)
	}
	failedEventID := fmt.Sprintf("evt_failed_pending_%d", suffix)
	failedPayload, err := json.Marshal(map[string]interface{}{
		"id": failedEventID, "object": "event", "type": "payment_intent.payment_failed",
		"data": map[string]interface{}{"object": map[string]interface{}{
			"id": paymentIntentID, "object": "payment_intent",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM audit.stripe_events WHERE event_id=$1`, failedEventID)
	})
	if err := service.HandleWebhook(ctx, failedPayload, testStripeSignature(failedPayload, webhookSecret, time.Now().Unix())); err != nil {
		t.Fatalf("pending failed attempt should remain retryable: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM billing.payments WHERE id=$1`, paymentID).Scan(&beforePaymentStatus); err != nil || beforePaymentStatus != "processing" {
		t.Fatalf("payment_failed changed pending intent: status=%s err=%v", beforePaymentStatus, err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)

	run := func() {
		<-start

		runCtx, runCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer runCancel()

		errs <- service.HandleWebhook(
			runCtx,
			payload,
			signature,
		)
	}

	go run()
	go run()

	close(start)

	err1 := <-errs
	err2 := <-errs

	if err1 != nil {
		t.Fatalf("first concurrent webhook failed: %v", err1)
	}

	if err2 != nil {
		t.Fatalf("second concurrent webhook failed: %v", err2)
	}

	// --------------------------------------------------------
	// ASSERT STRIPE EVENT
	// --------------------------------------------------------

	var eventCount int
	var processed bool

	err = pool.QueryRow(
		ctx,
		`
		SELECT
			COUNT(*),
			COALESCE(bool_and(processed_at IS NOT NULL), false)
		FROM audit.stripe_events
		WHERE event_id = $1
		`,
		stripeEventID,
	).Scan(&eventCount, &processed)
	if err != nil {
		t.Fatalf("read stripe event: %v", err)
	}

	if eventCount != 1 {
		t.Fatalf(
			"expected exactly 1 stripe event row, got %d",
			eventCount,
		)
	}

	if !processed {
		t.Fatal("stripe event was not marked processed")
	}

	// --------------------------------------------------------
	// ASSERT ORDER
	// --------------------------------------------------------

	var orderStatus string
	var paymentStatus string

	err = pool.QueryRow(
		ctx,
		`
		SELECT status::text, payment_status
		FROM billing.orders
		WHERE id = $1
		`,
		orderID,
	).Scan(&orderStatus, &paymentStatus)
	if err != nil {
		t.Fatalf("read order: %v", err)
	}

	if orderStatus != "completed" {
		t.Fatalf("expected completed order, got %q", orderStatus)
	}

	if paymentStatus != "paid" {
		t.Fatalf("expected paid order, got %q", paymentStatus)
	}

	// --------------------------------------------------------
	// ASSERT PAYMENT
	// --------------------------------------------------------

	var finalPaymentStatus string

	err = pool.QueryRow(
		ctx,
		`
		SELECT status
		FROM billing.payments
		WHERE id = $1
		`,
		paymentID,
	).Scan(&finalPaymentStatus)
	if err != nil {
		t.Fatalf("read payment: %v", err)
	}

	if finalPaymentStatus != "completed" {
		t.Fatalf(
			"expected completed payment, got %q",
			finalPaymentStatus,
		)
	}
	lateCancelID := fmt.Sprintf("evt_late_cancel_%d", suffix)
	lateCancelPayload, err := json.Marshal(map[string]interface{}{
		"id": lateCancelID, "object": "event", "type": "payment_intent.canceled",
		"data": map[string]interface{}{"object": map[string]interface{}{
			"id": paymentIntentID, "object": "payment_intent",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM audit.stripe_events WHERE event_id=$1`, lateCancelID)
	})
	if err := service.HandleWebhook(ctx, lateCancelPayload, testStripeSignature(lateCancelPayload, webhookSecret, time.Now().Unix())); err != nil {
		t.Fatalf("late cancellation failed: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM billing.payments WHERE id=$1`, paymentID).Scan(&finalPaymentStatus); err != nil || finalPaymentStatus != "completed" {
		t.Fatalf("late cancel changed completed payment: status=%s err=%v", finalPaymentStatus, err)
	}

	// --------------------------------------------------------
	// ASSERT TICKET + INVENTORY
	// --------------------------------------------------------

	var totalTickets int
	var soldTickets int

	err = pool.QueryRow(
		ctx,
		`
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'sold')
		FROM ticketing.tickets
		WHERE order_id = $1
		`,
		orderID,
	).Scan(&totalTickets, &soldTickets)
	if err != nil {
		t.Fatalf("count tickets: %v", err)
	}

	if totalTickets != 1 || soldTickets != 1 {
		t.Fatalf(
			"expected exactly one sold ticket; total=%d sold=%d",
			totalTickets,
			soldTickets,
		)
	}

	var reservedQuantity int
	var soldQuantity int
	var availableQuantity int

	err = pool.QueryRow(
		ctx,
		`
		SELECT
			reserved_quantity,
			sold_quantity,
			available_quantity
		FROM ticketing.ticket_types
		WHERE id = $1
		`,
		ticketTypeID,
	).Scan(
		&reservedQuantity,
		&soldQuantity,
		&availableQuantity,
	)
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}

	if reservedQuantity != 0 ||
		soldQuantity != 1 ||
		availableQuantity != 0 {

		t.Fatalf(
			"invalid inventory after concurrent webhooks: reserved=%d sold=%d available=%d",
			reservedQuantity,
			soldQuantity,
			availableQuantity,
		)
	}

	t.Logf(
		"same Stripe event delivered concurrently remained idempotent: event_rows=%d order=%s payment=%s tickets=%d sold=%d reserved=%d available=%d",
		eventCount,
		orderStatus,
		finalPaymentStatus,
		totalTickets,
		soldTickets,
		reservedQuantity,
		availableQuantity,
	)

	// A provider refund without a verified ticket-level request is a durable
	// financial exception. The signed event must remain unprocessed, and a
	// matching amount must never select or revoke a ticket by inference.
	refundID := fmt.Sprintf("re_a5_external_%d", suffix)
	refundEventID := fmt.Sprintf("evt_a5_external_%d", suffix)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM billing.refunds WHERE payment_id=$1`, paymentID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM audit.stripe_events WHERE event_id=$1`, refundEventID)
	})
	body, err := json.Marshal(map[string]any{
		"id": refundEventID, "object": "event", "type": "refund.updated",
		"data": map[string]any{"object": map[string]any{
			"id": refundID, "object": "refund", "payment_intent": paymentIntentID,
			"amount": 500, "currency": "mxn", "status": "succeeded",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	service.SetRefundReconciliationEnabled(false)
	if err := service.HandleWebhook(ctx, body, testStripeSignature(body, webhookSecret, time.Now().Unix())); err == nil {
		t.Fatal("disabled ticket refund reconciliation accepted a provider event")
	}
	var disabledRefunds int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM billing.refunds WHERE provider_refund_id=$1`, refundID).Scan(&disabledRefunds); err != nil {
		t.Fatal(err)
	}
	if disabledRefunds != 0 {
		t.Fatal("disabled refund path changed the financial ledger")
	}
	service.SetRefundReconciliationEnabled(true)
	if err := service.HandleWebhook(ctx, body, testStripeSignature(body, webhookSecret, time.Now().Unix())); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("external refund was not held for ticket review: %v", err)
	}
	if got := refundState(t, ctx, pool, paymentID, orderID, ticketID, ticketTypeID); got != "succeeded|review_required|completed|partially_refunded|partially_refunded|sold|1" {
		t.Fatalf("external refund changed the ticket or lost financial state: %s", got)
	}
	var refundProcessed bool
	if err := pool.QueryRow(ctx, `SELECT processed_at IS NOT NULL FROM audit.stripe_events WHERE event_id=$1`, refundEventID).Scan(&refundProcessed); err != nil {
		t.Fatal(err)
	}
	if refundProcessed {
		t.Fatal("external refund event was falsely marked reconciled")
	}
}

func refundState(t *testing.T, ctx context.Context, pool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, paymentID, orderID, ticketID, ticketTypeID int64) string {
	t.Helper()
	var provider, review, order, orderPayment, payment, ticket string
	var sold int64
	err := pool.QueryRow(ctx, `SELECT (SELECT status FROM billing.refunds WHERE payment_id=$1 ORDER BY id LIMIT 1),
		(SELECT reconciliation_status FROM billing.refunds WHERE payment_id=$1 ORDER BY id LIMIT 1),
		(SELECT status::text FROM billing.orders WHERE id=$2),(SELECT payment_status FROM billing.orders WHERE id=$2),
		(SELECT status FROM billing.payments WHERE id=$1),(SELECT status::text FROM ticketing.tickets WHERE id=$3),
		(SELECT sold_quantity FROM ticketing.ticket_types WHERE id=$4)`, paymentID, orderID, ticketID, ticketTypeID).
		Scan(&provider, &review, &order, &orderPayment, &payment, &ticket, &sold)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d", provider, review, order, orderPayment, payment, ticket, sold)
}

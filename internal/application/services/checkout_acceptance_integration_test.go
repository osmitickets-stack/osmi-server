package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	paymentdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/payment"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"github.com/stripe/stripe-go/v83"
)

func TestVersionedCheckoutAcceptanceIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	ensureStripeTestProvider(t, pool)
	typeID := concurrencyTicketType(t, pool, 5)
	var publicTypeID string
	if err := pool.QueryRow(ctx, `SELECT public_uuid::text FROM ticketing.ticket_types WHERE id=$1`, typeID).
		Scan(&publicTypeID); err != nil {
		t.Fatal(err)
	}
	guestEmail := fmt.Sprintf("osmi-acceptance-guest-%d@example.invalid", typeID)
	accountEmail := fmt.Sprintf("osmi-acceptance-account-%d@example.invalid", typeID)
	var userID int64
	var userPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash,is_active,email_verified)
		VALUES($1,'test-only',true,true) RETURNING id,public_uuid::text`, accountEmail).
		Scan(&userID, &userPublicID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, q := range []string{
			`DELETE FROM billing.checkout_acceptances WHERE order_id IN
				(SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))`,
			`DELETE FROM billing.payments WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))`,
			`DELETE FROM billing.ticket_price_snapshots WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))`,
			`DELETE FROM ticketing.tickets WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))`,
			`DELETE FROM billing.order_items WHERE order_id IN (SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))`,
			`DELETE FROM billing.orders WHERE customer_email IN ($1,$2)`,
		} {
			if _, err := pool.Exec(cleanup, q, guestEmail, accountEmail); err != nil {
				t.Error(err)
			}
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM crm.customers WHERE user_id=$1`, userID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM auth.users WHERE id=$1`, userID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.checkout_policy_versions WHERE version IN ('acceptance-test-v1','acceptance-test-v2')`); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO crm.customers(user_id,full_name,email) VALUES($1,'Synthetic Buyer',$2)`, userID, accountEmail); err != nil {
		t.Fatal(err)
	}
	activate := func(version string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO billing.checkout_policy_versions(version,terms_sha256,privacy_notice_sha256,published_at)
			VALUES($1,sha256(convert_to($1||'-terms','UTF8')),sha256(convert_to($1||'-notice','UTF8')),now())`, version); err != nil {
			t.Fatal(err)
		}
	}
	activate("acceptance-test-v1")

	signer, err := security.NewTicketCredentialService("acceptance-test", bytes.Repeat([]byte{0x47}, 32))
	if err != nil {
		t.Fatal(err)
	}
	orderRepo := postgres.NewOrderRepository(pool)
	ticketRepo := postgres.NewTicketRepository(pool)
	typeRepo := postgres.NewTicketTypeRepository(pool)
	orders := NewOrderService(orderRepo, postgres.NewCustomerRepository(pool), typeRepo, ticketRepo, signer)
	provider := &organizerCheckoutProvider{intent: &stripe.PaymentIntent{
		ID: fmt.Sprintf("pi_synthetic_acceptance_%d", typeID), ClientSecret: "synthetic_no_network",
		Amount: 1000, Currency: stripe.CurrencyMXN, Status: stripe.PaymentIntentStatusRequiresPaymentMethod,
	}}
	payments := NewPaymentService(postgres.NewPaymentRepository(pool), orderRepo, ticketRepo, typeRepo, nil, provider, "")
	request := func(address string) *orderdto.CreateOrderRequest {
		return &orderdto.CreateOrderRequest{
			CheckoutAttemptID: testCheckoutAttemptID(), CheckoutProof: testCheckoutProof(),
			CustomerEmail: address, CustomerName: "Synthetic Buyer",
			Items: []orderdto.CreateOrderItemRequest{{TicketTypeID: publicTypeID, Quantity: 1}},
		}
	}

	legacy, _, err := orders.CreateOrder(ctx, request(guestEmail))
	if err != nil {
		t.Fatal(err)
	}
	orders.RequireCheckoutAcceptance()
	payments.RequireCheckoutAcceptance()
	_, err = payments.CreatePaymentIntent(ctx, &paymentdto.CreatePaymentIntentRequest{OrderID: legacy.PublicID})
	if !errors.Is(err, ErrCheckoutAcceptanceRequired) || provider.creates != 0 || provider.reads != 0 {
		t.Fatalf("pending order without evidence reached simulated Stripe: %v", err)
	}
	for _, candidate := range []struct {
		version  string
		accepted bool
	}{
		{"", false}, {"acceptance-test-v1", false}, {"invalid/version", true}, {"unknown-version", true},
	} {
		req := request(guestEmail)
		req.CheckoutPolicyVersion, req.CheckoutTermsAccepted = candidate.version, candidate.accepted
		if _, _, err := orders.CreateOrder(ctx, req); !errors.Is(err, ErrCheckoutAcceptanceRequired) {
			t.Fatalf("missing or invalid acceptance passed: %v", err)
		}
	}

	guest := request(guestEmail)
	guest.CheckoutPolicyVersion, guest.CheckoutTermsAccepted = "acceptance-test-v1", true
	type checkoutResult struct {
		orderID int64
		err     error
	}
	result := make(chan checkoutResult, 2)
	var start sync.WaitGroup
	start.Add(1)
	for range 2 {
		go func() {
			start.Wait()
			order, _, err := orders.CreateOrder(ctx, guest)
			if err != nil {
				result <- checkoutResult{err: err}
				return
			}
			result <- checkoutResult{orderID: order.ID}
		}()
	}
	start.Done()
	first, second := <-result, <-result
	if first.err != nil || second.err != nil || first.orderID != second.orderID {
		t.Fatalf("concurrent retry did not preserve one order: %v %v", first.err, second.err)
	}
	checkRecorded := func(orderID int64, buyerKind string) time.Time {
		t.Helper()
		var version, kind string
		var accepted time.Time
		if err := pool.QueryRow(ctx, `SELECT policy_version,buyer_kind,accepted_at FROM billing.checkout_acceptances WHERE order_id=$1`, orderID).
			Scan(&version, &kind, &accepted); err != nil || version != "acceptance-test-v1" || kind != buyerKind || accepted.IsZero() {
			t.Fatalf("acceptance evidence not tied to order: %v", err)
		}
		return accepted
	}
	acceptedAt := checkRecorded(first.orderID, "guest")
	account := request(accountEmail)
	account.CheckoutPolicyVersion, account.CheckoutTermsAccepted = "acceptance-test-v1", true
	accountOrder, _, err := orders.CreateOrder(osmicontext.WithUserID(ctx, userPublicID), account)
	if err != nil {
		t.Fatal(err)
	}
	checkRecorded(accountOrder.ID, "account")

	if _, err := pool.Exec(ctx, `UPDATE billing.checkout_policy_versions SET retired_at=now() WHERE version='acceptance-test-v1'`); err != nil {
		t.Fatal(err)
	}
	activate("acceptance-test-v2")
	oldVersion := request(guestEmail)
	oldVersion.CheckoutPolicyVersion, oldVersion.CheckoutTermsAccepted = "acceptance-test-v1", true
	if _, _, err := orders.CreateOrder(ctx, oldVersion); !errors.Is(err, ErrCheckoutAcceptanceRequired) {
		t.Fatalf("new order used retired policy: %v", err)
	}
	changed := *guest
	changed.CheckoutPolicyVersion = "acceptance-test-v2"
	if _, _, err := orders.CreateOrder(ctx, &changed); !errors.Is(err, ErrCheckoutAcceptanceRequired) {
		t.Fatalf("retry rewrote original acceptance: %v", err)
	}
	retry, _, err := orders.CreateOrder(ctx, guest)
	if err != nil || retry.ID != first.orderID || !checkRecorded(first.orderID, "guest").Equal(acceptedAt) {
		t.Fatalf("valid retry lost accepted version or timestamp: %v", err)
	}
	if _, err := payments.CreatePaymentIntent(ctx, &paymentdto.CreatePaymentIntentRequest{OrderID: retry.PublicID}); err != nil || provider.creates != 1 {
		t.Fatalf("accepted order could not reach the simulated processor: %v", err)
	}
	var savedOrders, acceptances, reservations int
	if err := pool.QueryRow(ctx, `SELECT count(*),
	    (SELECT count(*) FROM billing.checkout_acceptances WHERE order_id IN
	     (SELECT id FROM billing.orders WHERE customer_email IN ($1,$2))),
	    (SELECT count(*) FROM ticketing.tickets WHERE ticket_type_id=$3)
	    FROM billing.orders WHERE customer_email IN ($1,$2)`, guestEmail, accountEmail, typeID).
		Scan(&savedOrders, &acceptances, &reservations); err != nil || savedOrders != 3 || acceptances != 2 || reservations != 3 {
		t.Fatalf("invalid or repeated acceptance created unexpected effects: orders=%d accepts=%d reservations=%d err=%v",
			savedOrders, acceptances, reservations, err)
	}
}

package services

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
)

func TestRefundReconcilesOnlySelectedTicketIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	typeID := concurrencyTicketType(t, pool, 2)
	providerID := ensureStripeTestProvider(t, pool)
	var eventID, orderID, paymentID, requestID int64
	var ticketIDs [2]int64
	var requestPublicID string
	suffix := time.Now().UnixNano()
	intentID := fmt.Sprintf("pi_a5_refund_%d", suffix)
	selectedRefundID := fmt.Sprintf("re_a5_selected_%d", suffix)
	externalRefundID := fmt.Sprintf("re_a5_external_%d", suffix)
	if err := pool.QueryRow(ctx, `SELECT event_id FROM ticketing.ticket_types WHERE id=$1`, typeID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `INSERT INTO billing.orders(customer_email,customer_name,subtotal,tax_amount,service_fee_amount,discount_amount,total_amount,currency,status,payment_status)
		VALUES ($1,'Synthetic Buyer',20,0,0,0,20,'MXN','completed','paid') RETURNING id`, fmt.Sprintf("refund-%d@example.invalid", suffix)).Scan(&orderID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.order_items(order_id,ticket_type_id,quantity,unit_price,total_price,base_price)
		VALUES ($1,$2,2,10,20,10)`, orderID, typeID); err != nil {
		t.Fatal(err)
	}
	for i := range ticketIDs {
		if err := tx.QueryRow(ctx, `INSERT INTO ticketing.tickets(ticket_type_id,event_id,order_id,code,secret_hash,status,final_price,currency,sold_at)
			VALUES ($1,$2,$3,$4,'synthetic-secret','sold',10,'MXN',now()) RETURNING id`,
			typeID, eventID, orderID, fmt.Sprintf("A5-REFUND-%d-%d", suffix, i)).Scan(&ticketIDs[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing.ticket_price_snapshots(ticket_id,order_id,currency,face_minor,paid_minor,policy_version)
			VALUES ($1,$2,'MXN',1000,1000,'checkout-zero-fees-v1')`, ticketIDs[i], orderID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE ticketing.ticket_types SET sold_quantity=2 WHERE id=$1`, typeID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO billing.payments(order_id,provider_id,provider_transaction_id,amount,currency,status,payment_method)
		VALUES ($1,$2,$3,20,'MXN','completed','card') RETURNING id`, orderID, providerID, intentID).Scan(&paymentID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO billing.refund_requests(order_id,payment_id,reason_code,status,requested_minor,approved_minor,customer_refund_minor,policy_version,provider_idempotency_key)
		VALUES ($1,$2,'voluntary','processing',1000,1000,1000,'checkout-zero-fees-v1',$3) RETURNING id,public_uuid::text`,
		orderID, paymentID, fmt.Sprintf("osmi-a5-refund-%d", suffix)).Scan(&requestID, &requestPublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_request_tickets(request_id,ticket_id,amount_minor) VALUES ($1,$2,1000)`, requestID, ticketIDs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_ticket_claims(ticket_id,request_id) VALUES ($1,$2)`, ticketIDs[0], requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO billing.refund_ticket_holds(ticket_id,request_id) VALUES ($1,$2)`, ticketIDs[0], requestID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, q := range []string{
			`DELETE FROM billing.refund_request_audit WHERE request_id=$1`,
			`DELETE FROM billing.refund_ticket_holds WHERE request_id=$1`,
			`DELETE FROM billing.refund_ticket_claims WHERE request_id=$1`,
			`DELETE FROM billing.refund_request_tickets WHERE request_id=$1`,
			`DELETE FROM billing.refunds WHERE request_id=$1`,
		} {
			if _, err := pool.Exec(cleanup, q, requestID); err != nil {
				t.Error(err)
			}
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.refunds WHERE payment_id=$1`, paymentID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.refund_requests WHERE id=$1`, requestID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.payments WHERE id=$1`, paymentID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.ticket_price_snapshots WHERE order_id=$1`, orderID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM ticketing.tickets WHERE order_id=$1`, orderID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.order_items WHERE order_id=$1`, orderID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.orders WHERE id=$1`, orderID); err != nil {
			t.Error(err)
		}
	})
	repo := postgres.NewPaymentRepository(pool)
	ticketRepo := postgres.NewTicketRepository(pool)
	held, err := ticketRepo.IsRefundHeld(ctx, ticketIDs[0])
	if err != nil || !held {
		t.Fatalf("selected ticket lacks processing hold: held=%t err=%v", held, err)
	}
	checkTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticketRepo.CheckInTx(ctx, checkTx, ticketIDs[0], time.Now(), "qr_code", "isolated", nil); !errors.Is(err, repository.ErrTicketNotAvailable) {
		t.Fatalf("processing hold allowed check-in: %v", err)
	}
	if err := checkTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	selected := repository.StripeRefund{ID: selectedRefundID, PaymentIntentID: intentID, RequestPublicID: requestPublicID,
		AmountMinor: 1000, Currency: "MXN", Status: "succeeded"}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- repo.ReconcileStripeRefund(ctx, selected)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for result := range results {
		if result != nil {
			t.Fatalf("concurrent selected refund was not idempotent: %v", result)
		}
	}
	var selectedState, otherState, requestState, paymentState string
	var selectedAudit, soldQuantity int
	if err := pool.QueryRow(ctx, `SELECT (SELECT status::text FROM ticketing.tickets WHERE id=$1),
		(SELECT status::text FROM ticketing.tickets WHERE id=$2),(SELECT status FROM billing.refund_requests WHERE id=$3),
		(SELECT status FROM billing.payments WHERE id=$4),(SELECT count(*) FROM billing.refund_request_audit WHERE request_id=$3 AND to_status='succeeded'),
		(SELECT sold_quantity FROM ticketing.ticket_types WHERE id=$5)`, ticketIDs[0], ticketIDs[1], requestID, paymentID, typeID).
		Scan(&selectedState, &otherState, &requestState, &paymentState, &selectedAudit, &soldQuantity); err != nil {
		t.Fatal(err)
	}
	if selectedState != "refunded" || otherState != "sold" || requestState != "succeeded" || paymentState != "partially_refunded" || selectedAudit != 1 || soldQuantity != 2 {
		t.Fatalf("selected refund affected another ticket or duplicated audit: %s/%s/%s/%s audit=%d sold=%d", selectedState, otherState, requestState, paymentState, selectedAudit, soldQuantity)
	}
	checkTx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticketRepo.CheckInTx(ctx, checkTx, ticketIDs[0], time.Now(), "qr_code", "isolated", nil); !errors.Is(err, repository.ErrTicketNotAvailable) {
		t.Fatalf("refunded ticket allowed check-in: %v", err)
	}
	if err := ticketRepo.CheckInTx(ctx, checkTx, ticketIDs[1], time.Now(), "qr_code", "isolated", nil); err != nil {
		t.Fatalf("unselected ticket lost legitimate check-in: %v", err)
	}
	if err := checkTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// A signed failure is recorded, but the selected credential remains held
	// until an independent financial review confirms it is safe to reopen.
	var failedRequestID int64
	var failedRequestPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO billing.refund_requests(order_id,payment_id,reason_code,status,requested_minor,approved_minor,customer_refund_minor,policy_version,provider_idempotency_key)
		VALUES ($1,$2,'other','processing',1000,1000,1000,'checkout-zero-fees-v1',$3) RETURNING id,public_uuid::text`,
		orderID, paymentID, fmt.Sprintf("osmi-a5-failure-%d", suffix)).Scan(&failedRequestID, &failedRequestPublicID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, q := range []string{
			`DELETE FROM billing.refund_request_audit WHERE request_id=$1`,
			`DELETE FROM billing.refund_ticket_holds WHERE request_id=$1`,
			`DELETE FROM billing.refund_ticket_claims WHERE request_id=$1`,
			`DELETE FROM billing.refund_request_tickets WHERE request_id=$1`,
			`DELETE FROM billing.refunds WHERE request_id=$1`,
			`DELETE FROM billing.refund_requests WHERE id=$1`,
		} {
			if _, err := pool.Exec(cleanup, q, failedRequestID); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO billing.refund_request_tickets(request_id,ticket_id,amount_minor) VALUES ($1,$2,1000)`, failedRequestID, ticketIDs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO billing.refund_ticket_claims(ticket_id,request_id) VALUES ($1,$2)`, ticketIDs[1], failedRequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO billing.refund_ticket_holds(ticket_id,request_id) VALUES ($1,$2)`, ticketIDs[1], failedRequestID); err != nil {
		t.Fatal(err)
	}
	failed := repository.StripeRefund{ID: fmt.Sprintf("re_a5_failed_%d", suffix), PaymentIntentID: intentID,
		RequestPublicID: failedRequestPublicID, AmountMinor: 1000, Currency: "MXN", Status: "failed"}
	if err := repo.ReconcileStripeRefund(ctx, failed); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("failed provider refund was falsely reconciled: %v", err)
	}
	if err := repo.ReconcileStripeRefund(ctx, failed); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("duplicate failed refund was falsely reconciled: %v", err)
	}
	var failedState string
	var failureAudits int
	if err := pool.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM billing.refund_request_audit WHERE request_id=$1 AND to_status='review_required') FROM billing.refund_requests WHERE id=$1`, failedRequestID).Scan(&failedState, &failureAudits); err != nil {
		t.Fatal(err)
	}
	held, err = ticketRepo.IsRefundHeld(ctx, ticketIDs[1])
	if err != nil || failedState != "review_required" || !held || failureAudits != 1 {
		t.Fatalf("provider failure reopened or duplicated review: status=%s held=%t audits=%d err=%v", failedState, held, failureAudits, err)
	}
	external := repository.StripeRefund{ID: externalRefundID, PaymentIntentID: intentID, AmountMinor: 1000, Currency: "MXN", Status: "succeeded"}
	if err := repo.ReconcileStripeRefund(ctx, external); !errors.Is(err, repository.ErrRefundReviewRequired) {
		t.Fatalf("external refund did not require review: %v", err)
	}
	var externalState, orderState string
	if err := pool.QueryRow(ctx, `SELECT (SELECT reconciliation_status FROM billing.refunds WHERE provider_refund_id=$1),
		(SELECT status::text FROM billing.orders WHERE id=$2),(SELECT status::text FROM ticketing.tickets WHERE id=$3)`, externalRefundID, orderID, ticketIDs[1]).
		Scan(&externalState, &orderState, &otherState); err != nil {
		t.Fatal(err)
	}
	if externalState != "review_required" || orderState != "completed" || otherState != "sold" {
		t.Fatalf("external refund guessed a ticket: %s/%s/%s", externalState, orderState, otherState)
	}
}
